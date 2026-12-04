// Package acpreg reads the public registry of Agent Client Protocol agents (Claude, Codex, Gemini, opencode, goose, Cursor
// and the others listed at agentclientprotocol.com) and says how to start each one on this machine.
//
// It looks for an installed agent only where a program is normally found: on PATH. It never searches the disk, reads another
// program's settings or downloads an agent's binary. An agent the registry distributes through npx or uvx is started through that
// tool, which fetches the pinned package on first use; an agent distributed as a binary must be installed by the person first.
package acpreg

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/anemos-labs/sleipnir/internal/provider"
)

// URL is the registry's address. Test binaries never reach it: a test that needs a registry serves one and sets URL.
var URL = "https://cdn.agentclientprotocol.com/registry/v1/latest/registry.json"

func init() {
	if testing.Testing() {
		URL = ""
	}
}

// TTL is how long a downloaded registry is used before it is downloaded again.
const TTL = 24 * time.Hour

// maxBytes bounds a registry download.
const maxBytes = 8 << 20

// Agent is one registry entry: its id (what an "acp:" model rule names), name, description and how it is distributed.
type Agent struct {
	ID           string       `json:"id"`
	Name         string       `json:"name"`
	Description  string       `json:"description,omitempty"`
	Version      string       `json:"version,omitempty"`
	Website      string       `json:"website,omitempty"`
	Distribution Distribution `json:"distribution"`
}

// Distribution says how an agent is had: per platform as an archive holding a program (Binary, keyed as "linux-x86_64"), or as
// a package that npx or uvx runs.
type Distribution struct {
	Binary map[string]Binary `json:"binary,omitempty"`
	NPX    *Package          `json:"npx,omitempty"`
	UVX    *Package          `json:"uvx,omitempty"`
}

// Binary is a platform's program: its path inside the archive and its arguments.
type Binary struct {
	Cmd  string   `json:"cmd"`
	Args []string `json:"args,omitempty"`
}

// Package is a package that npx or uvx runs, pinned to a version, with its arguments.
type Package struct {
	Package string   `json:"package"`
	Args    []string `json:"args,omitempty"`
}

// Launch is how to start an agent here: the command and arguments, and how they were found.
type Launch struct {
	Command string
	Args    []string
	// How is "installed" (the agent's program is on PATH), "npx" or "uvx" (the tool fetches the pinned package on first use).
	How string
}

// Parse reads a registry document: {"agents": [...]}. Entries without an id are left out; ids, names and descriptions are made
// printable and bounded.
func Parse(body []byte) ([]Agent, error) {
	var doc struct {
		Agents []Agent `json:"agents"`
	}
	if err := json.Unmarshal(body, &doc); err != nil {
		return nil, fmt.Errorf("acp registry: %s", provider.SanitizeText(err.Error(), 200))
	}
	out := make([]Agent, 0, len(doc.Agents))
	for _, a := range doc.Agents {
		a.ID = strings.ToLower(provider.SanitizeText(a.ID, 80))
		if a.ID == "" || strings.ContainsAny(a.ID, " /\\") {
			continue
		}
		a.Name = provider.SanitizeText(a.Name, 120)
		a.Description = provider.SanitizeText(a.Description, 400)
		a.Version = provider.SanitizeText(a.Version, 40)
		a.Website = provider.SanitizeText(a.Website, 200)
		out = append(out, a)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

// fetchMu serializes downloads and the cache file within the process.
var fetchMu sync.Mutex

// Load is the registry: the copy kept under cacheDir (acp-registry.json) when younger than TTL (any age when offline), else a
// download of ten seconds at most, which is then kept; an older copy stands in for a download that fails.
func Load(ctx context.Context, cacheDir string, offline bool) ([]Agent, error) {
	fetchMu.Lock()
	defer fetchMu.Unlock()
	path := filepath.Join(cacheDir, "acp-registry.json")
	var kept []Agent
	var keptErr error = errors.New("acp registry: no copy is kept here")
	if st, err := os.Stat(path); err == nil {
		if b, err := os.ReadFile(path); err == nil {
			if kept, keptErr = Parse(b); keptErr == nil && (offline || time.Since(st.ModTime()) < TTL) {
				return kept, nil
			}
		}
	}
	if offline || URL == "" {
		return kept, keptErr
	}
	cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	b, err := fetch(cctx)
	if err != nil {
		if keptErr == nil {
			return kept, nil
		}
		return nil, err
	}
	agents, err := Parse(b)
	if err != nil {
		return kept, err
	}
	if cacheDir != "" && os.MkdirAll(cacheDir, 0o700) == nil {
		tmp := path + ".tmp"
		if os.WriteFile(tmp, b, 0o600) == nil {
			_ = os.Rename(tmp, path)
		}
	}
	return agents, nil
}

// fetch downloads the registry document.
func fetch(ctx context.Context) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, URL, nil)
	if err != nil {
		return nil, err
	}
	hc := provider.HardenClient(&http.Client{Timeout: 10 * time.Second, Transport: provider.ProxyTransport()})
	resp, err := hc.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("acp registry: http %d", resp.StatusCode)
	}
	return provider.ReadCapped(resp.Body, maxBytes)
}

// platform is this machine's key in Distribution.Binary.
func platform() string {
	arch := map[string]string{"amd64": "x86_64", "arm64": "aarch64"}[runtime.GOARCH]
	if arch == "" {
		arch = runtime.GOARCH
	}
	return runtime.GOOS + "-" + arch
}

// lookPath finds a program on PATH; tests replace it.
var lookPath = defaultLookPath

// defaultLookPath is exec.LookPath.
var defaultLookPath = exec.LookPath

// Resolve says how to start agent a here: its program when that is on PATH (by the name the registry gives it), else through
// npx or uvx when the registry distributes it so and the tool is on PATH. An agent distributed only as a binary that is not
// installed is an error that says so.
func Resolve(a Agent) (Launch, error) {
	if b, ok := a.Distribution.Binary[platform()]; ok && b.Cmd != "" {
		if p, err := lookPath(filepath.Base(b.Cmd)); err == nil {
			return Launch{Command: p, Args: append([]string(nil), b.Args...), How: "installed"}, nil
		}
	}
	if pk := a.Distribution.NPX; pk != nil && pk.Package != "" {
		if p, err := lookPath("npx"); err == nil {
			return Launch{Command: p, Args: append([]string{"-y", pk.Package}, pk.Args...), How: "npx"}, nil
		}
	}
	if pk := a.Distribution.UVX; pk != nil && pk.Package != "" {
		if p, err := lookPath("uvx"); err == nil {
			return Launch{Command: p, Args: append([]string{pk.Package}, pk.Args...), How: "uvx"}, nil
		}
	}
	switch {
	case len(a.Distribution.Binary) > 0:
		name := a.ID
		if b, ok := a.Distribution.Binary[platform()]; ok && b.Cmd != "" {
			name = filepath.Base(b.Cmd)
		}
		return Launch{}, fmt.Errorf("%s is not installed: put %s on PATH (see %s)", a.Name, name, firstNonEmpty(a.Website, "its website"))
	case a.Distribution.NPX != nil:
		return Launch{}, fmt.Errorf("%s runs through npx, which is not on PATH (install Node.js)", a.Name)
	case a.Distribution.UVX != nil:
		return Launch{}, fmt.Errorf("%s runs through uvx, which is not on PATH (install uv)", a.Name)
	}
	return Launch{}, fmt.Errorf("%s has no distribution for %s", a.Name, platform())
}

// Find is the agent of agents with id.
func Find(agents []Agent, id string) (Agent, bool) {
	id = strings.ToLower(strings.TrimSpace(id))
	for _, a := range agents {
		if a.ID == id {
			return a, true
		}
	}
	return Agent{}, false
}

// firstNonEmpty is the first non-empty string.
func firstNonEmpty(ss ...string) string {
	for _, s := range ss {
		if s != "" {
			return s
		}
	}
	return ""
}
