package browser

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
)

// CommandNames are the names a Chrome or Chromium is installed under on PATH, in order of preference.
var CommandNames = []string{
	"google-chrome", "google-chrome-stable", "chromium", "chromium-browser", "chrome", "chrome-headless-shell",
	"microsoft-edge", "microsoft-edge-stable", "msedge", "brave-browser",
}

// InstallPaths are where installers put a Chrome or Chromium on each system. "~" is the home directory, ${VAR} an environment
// variable, and a "*" matches any version directory.
var InstallPaths = map[string][]string{
	"darwin": {
		"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
		"/Applications/Chromium.app/Contents/MacOS/Chromium",
		"/Applications/Google Chrome Canary.app/Contents/MacOS/Google Chrome Canary",
		"/Applications/Microsoft Edge.app/Contents/MacOS/Microsoft Edge",
		"/Applications/Brave Browser.app/Contents/MacOS/Brave Browser",
		"~/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
		"~/Applications/Chromium.app/Contents/MacOS/Chromium",
		"~/Library/Caches/ms-playwright/chromium-*/chrome-mac*/Chromium.app/Contents/MacOS/Chromium",
	},
	"linux": {
		"/usr/bin/google-chrome", "/usr/bin/chromium", "/usr/bin/chromium-browser", "/snap/bin/chromium",
		"/opt/google/chrome/chrome", "/usr/lib/chromium/chromium", "/var/lib/flatpak/exports/bin/org.chromium.Chromium",
		"~/.local/share/flatpak/exports/bin/org.chromium.Chromium", "/usr/bin/microsoft-edge",
		"~/.cache/ms-playwright/chromium-*/chrome-linux*/chrome",
		"~/.cache/ms-playwright/chromium_headless_shell-*/chrome-*/chrome-headless-shell",
	},
	"windows": {
		"${ProgramFiles}/Google/Chrome/Application/chrome.exe",
		"${ProgramFiles(x86)}/Google/Chrome/Application/chrome.exe",
		"${LOCALAPPDATA}/Google/Chrome/Application/chrome.exe",
		"${ProgramFiles}/Chromium/Application/chrome.exe",
		"${LOCALAPPDATA}/Chromium/Application/chrome.exe",
		"${ProgramFiles(x86)}/Microsoft/Edge/Application/msedge.exe",
		"${ProgramFiles}/Microsoft/Edge/Application/msedge.exe",
		"${LOCALAPPDATA}/ms-playwright/chromium-*/chrome-win*/chrome.exe",
	},
}

// ErrNotFound says that no Chrome or Chromium was found.
var ErrNotFound = errors.New("no Chrome or Chromium was found")

// Find returns the browser program to run: configured (tools.browser_path), else the first of the usual command names on
// PATH, else the first of the usual install paths of this system. A configured program that does not exist is an error that
// says so; nothing found is ErrNotFound wrapped with how to install one.
func Find(configured string) (string, error) {
	if named := strings.TrimSpace(configured); named != "" {
		if p, err := exec.LookPath(expand(named)); err == nil {
			return p, nil
		}
		return "", fmt.Errorf("the browser %q (tools.browser_path) cannot be run: it does not exist or is not executable", named)
	}
	for _, n := range CommandNames {
		if p, err := exec.LookPath(n); err == nil {
			return p, nil
		}
	}
	for _, pat := range InstallPaths[runtime.GOOS] {
		matches, _ := filepath.Glob(expand(pat))
		sort.Sort(sort.Reverse(sort.StringSlice(matches))) // the newest version directory first
		for _, m := range matches {
			if fi, err := os.Stat(m); err == nil && !fi.IsDir() {
				return m, nil
			}
		}
	}
	return "", fmt.Errorf("%w: %s", ErrNotFound, InstallHint())
}

// InstallHint says how to install a browser on this system, and how to name one that is installed elsewhere.
func InstallHint() string {
	how := "install Google Chrome or Chromium"
	switch runtime.GOOS {
	case "darwin":
		how = "install Google Chrome, or Chromium with `brew install --cask chromium`"
	case "windows":
		how = "install Google Chrome, or Chromium with `winget install --id Hibbiki.Chromium -e`"
	case "linux":
		how = "install Chromium with your package manager (`sudo apt install chromium`, `sudo dnf install chromium`) or `npx playwright install chromium`"
	}
	return how + "; a browser installed elsewhere is named with tools.browser_path (SLEIPNIR_TOOLS_BROWSER_PATH)"
}

// expand replaces a leading "~" with the home directory and ${VAR} with the environment's value.
func expand(p string) string {
	if p == "~" || strings.HasPrefix(p, "~/") {
		if h, err := os.UserHomeDir(); err == nil {
			p = h + p[1:]
		}
	}
	return os.Expand(p, os.Getenv)
}
