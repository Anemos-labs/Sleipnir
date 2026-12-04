package session

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/anemos-labs/sleipnir/internal/lore"
)

// The code index an earlier version kept under the key of the project's path as typed through a link is moved to the key of the
// resolved path, so its vectors are not paid for again; one that is there already is left alone.
func TestEarlierCodeIndexMovesToTheResolvedKey(t *testing.T) {
	t.Setenv("SLEIPNIR_HOME", "")
	home, repo := t.TempDir(), t.TempDir()
	link := filepath.Join(t.TempDir(), "linked")
	if err := os.Symlink(repo, link); err != nil {
		t.Skipf("no symbolic links here: %v", err)
	}
	earlier := codeIndexPath(home, lore.TypedKey(link), "vec/e")
	if err := os.MkdirAll(filepath.Dir(earlier), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(earlier, []byte("vectors"), 0o600); err != nil {
		t.Fatal(err)
	}
	file := CodeIndexPath(home, link, "vec/e")
	if file != CodeIndexPath(home, repo, "vec/e") || file == earlier {
		t.Fatalf("index %s through the link, %s at the real path, earlier %s", file, CodeIndexPath(home, repo, "vec/e"), earlier)
	}
	adoptEarlierIndex(home, link, "vec/e", file)
	if b, err := os.ReadFile(file); err != nil || string(b) != "vectors" {
		t.Errorf("the earlier index was not moved: %q %v", b, err)
	}
	if _, err := os.Stat(filepath.Dir(earlier)); !os.IsNotExist(err) {
		t.Errorf("the earlier folder stays: %v", err)
	}
}
