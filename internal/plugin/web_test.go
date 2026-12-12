package plugin

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"
)

// TestWebPartRules: the web field is read from plugin API 2 on (an API 1 plugin loads without it, and Check says why), its slot is
// panel unless it names another, and a slot, a path or a height out of bounds stops the plugin from loading.
func TestWebPartRules(t *testing.T) {
	load := func(manifest string) (Manifest, []Problem, error) {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, ManifestFile), []byte(manifest), 0o600); err != nil {
			t.Fatal(err)
		}
		m, err := LoadDir(dir)
		_, ps := Check(dir, nil)
		return m, ps, err
	}
	m, ps, err := load(`{"id":"old","api":1,"web":{"script":"web/a.js","slot":"avatar"}}`)
	if err != nil || m.Web != nil {
		t.Fatalf("an API 1 plugin with a web field: %+v %v", m.Web, err)
	}
	if len(ps) != 1 || !strings.Contains(ps[0].What, `"web" is read from plugin API 2 on`) {
		t.Errorf("problems: %v", ps)
	}
	m, ps, err = load(`{"id":"new","title":"New","api":2,"web":{"script":"web/a.js"}}`)
	if err != nil || m.Web == nil || m.Web.Slot != SlotPanel || m.Web.Title != "New" || len(ps) != 0 {
		t.Fatalf("defaults: %+v %v %v", m.Web, ps, err)
	}
	if c := m.Contributes; len(c) != 1 || c[0] != (Contribution{KindWebPart, SlotPanel}) {
		t.Errorf("contributions: %v", c)
	}
	long := strings.Repeat("a", 79) + "é"
	m, _, err = load(`{"id":"t","api":2,"web":{"script":"web/a.js","title":"` + long + `"}}`)
	if err != nil || m.Web == nil || m.Web.Title != strings.Repeat("a", 79) || !utf8.ValidString(m.Web.Title) {
		t.Errorf("a long title is cut at a whole character: %q %v", m.Web.Title, err)
	}
	for _, bad := range []string{
		`{"id":"b","api":2,"web":{"script":"web/a.js","slot":"sidebar"}}`,
		`{"id":"b","api":2,"web":{"script":"../a.js"}}`,
		`{"id":"b","api":2,"web":{"script":"/etc/a.js"}}`,
		`{"id":"b","api":2,"web":{"script":"web\\a.js"}}`,
		`{"id":"b","api":2,"web":{"script":"web/a.txt"}}`,
		`{"id":"b","api":2,"web":{"script":"web/a.js","style":"web/a.js"}}`,
		`{"id":"b","api":2,"web":{"script":"web/a.js","height":5000}}`,
		`{"id":"b","api":2,"web":{}}`,
		`{"id":"b","api":2,"web":"web/a.js"}`,
	} {
		if _, _, err := load(bad); err == nil {
			t.Errorf("loaded: %s", bad)
		}
	}
}

// TestWebFileStaysInsideThePlugin: a web part's file is read through the plugin's directory, so a link cannot lead out of it.
func TestWebFileStaysInsideThePlugin(t *testing.T) {
	dir, out := t.TempDir(), t.TempDir()
	secret := filepath.Join(out, "secret.js")
	if err := os.WriteFile(secret, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "web"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(secret, filepath.Join(dir, "web", "a.js")); err != nil {
		t.Skip("no symbolic links here:", err)
	}
	if b, err := WebFile(dir, "web/a.js"); err == nil {
		t.Fatalf("read %q through a link out of the plugin", b)
	}
	if err := os.WriteFile(filepath.Join(dir, "web", "big.js"), make([]byte, WebMaxBytes+1), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := WebFile(dir, "web/big.js"); err == nil {
		t.Fatal("a file over the bound was read")
	}
}
