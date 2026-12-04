package wsvc

import "testing"

// .git is never served, however a file system lets it be named.
func TestGitDirNameCoversEverySpelling(t *testing.T) {
	for seg, want := range map[string]bool{".git": true, ".GIT": true, ".Git": true, ".git.": true, ".git ": true, "GIT~1": true,
		"git~2": true, ".github": false, ".gitignore": false, "git": false, "src": false, ".": false} {
		if got := gitDirName(seg); got != want {
			t.Errorf("gitDirName(%q) = %v, want %v", seg, got, want)
		}
	}
}
