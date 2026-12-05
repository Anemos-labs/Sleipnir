package browser

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"testing"
)

// A profile left by a harness that is gone is removed when a browser starts; one whose harness runs stays.
func TestPruneProfilesOfGoneHarnesses(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("TMPDIR is not the temporary directory here")
	}
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	gone := exec.Command(os.Args[0], "-test.run=^$")
	if err := gone.Run(); err != nil {
		t.Fatal(err)
	}
	mk := func(name string, pid int) string {
		d := filepath.Join(tmp, name)
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
		if pid > 0 {
			_ = os.WriteFile(filepath.Join(d, ownerFile), []byte(strconv.Itoa(pid)), 0o600)
		}
		return d
	}
	dead, live, unowned := mk("sleipnir-browser-1", gone.Process.Pid), mk("sleipnir-browser-2", os.Getpid()), mk("sleipnir-browser-3", 0)
	sock := mk("org.chromium.Chromium.x1", 0)
	if err := os.Symlink(filepath.Join(sock, "SingletonSocket"), filepath.Join(dead, "SingletonSocket")); err != nil {
		t.Fatal(err)
	}
	pruneProfiles()
	if _, err := os.Stat(dead); !os.IsNotExist(err) {
		t.Error("the profile of a gone harness was kept")
	}
	if _, err := os.Stat(sock); !os.IsNotExist(err) {
		t.Error("the socket directory of a gone harness's browser was kept")
	}
	for _, d := range []string{live, unowned} {
		if _, err := os.Stat(d); err != nil {
			t.Errorf("%s was removed", d)
		}
	}
}

// The browser is found where it is configured, and a configured program that is not there is an error that names it.
func TestFindConfigured(t *testing.T) {
	if _, err := Find(filepath.Join(t.TempDir(), "no-such-chrome")); err == nil {
		t.Fatal("a missing configured browser was taken")
	}
	exe, _ := os.Executable()
	if p, err := Find(exe); err != nil || p != exe {
		t.Fatalf("Find(%s) = %s, %v", exe, p, err)
	}
	if InstallHint() == "" {
		t.Fatal("no install hint")
	}
}

// A browser that stops leaves nothing in the temporary directory: neither its profile nor the directory of the socket its
// profile links to.
func TestStopLeavesNoTemporaryFiles(t *testing.T) {
	if testing.Short() || runtime.GOOS == "windows" {
		t.Skip("starts a browser; TMPDIR is not the temporary directory on Windows")
	}
	bin, err := Find("")
	if err != nil {
		t.Skipf("no browser: %v", err)
	}
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	p, _, err := launch(t.Context(), bin)
	if err != nil {
		t.Fatal(err)
	}
	p.stop()
	if left, _ := os.ReadDir(tmp); len(left) > 0 {
		var names []string
		for _, e := range left {
			names = append(names, e.Name())
		}
		t.Fatalf("left in the temporary directory: %v", names)
	}
}
