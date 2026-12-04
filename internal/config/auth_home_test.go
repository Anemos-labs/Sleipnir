package config

import (
	"os"
	"path/filepath"
	"testing"
)

// A key is saved only under a known home directory: with none, the path would be relative and the key would land in whatever
// directory the command runs in, a project's among them.
func TestAKeyIsNotSavedWithoutAHome(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	if err := SaveStoredKey("", "OPENAI_API_KEY", "sk-test"); err == nil {
		t.Fatal("a key was saved with no home directory")
	}
	if _, err := os.Stat(filepath.Join(dir, ".sleipnir", "auth.json")); err == nil {
		t.Fatal("the key was written into the working directory")
	}
}
