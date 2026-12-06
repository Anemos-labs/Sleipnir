package session

import "path/filepath"

// DefaultWorkspace is the folder sleipnir web's sessions work in when it starts outside a project with no --cwd: workspace in the
// state directory (SLEIPNIR_HOME, else ~/.sleipnir), as an absolute path. The state directory's write protection does not reach into
// it (perm.Config.StateWorkspace): it is a project of the person's, held to the project's own rules.
func DefaultWorkspace(home string) string {
	dir := filepath.Join(stateRoot(home), "workspace")
	if abs, err := filepath.Abs(dir); err == nil {
		return abs
	}
	return dir
}

// stateWorkspace is root when it is the default workspace (DefaultWorkspace), "" otherwise.
func stateWorkspace(home, root string) string {
	if root != "" && filepath.Clean(root) == DefaultWorkspace(home) {
		return filepath.Clean(root)
	}
	return ""
}
