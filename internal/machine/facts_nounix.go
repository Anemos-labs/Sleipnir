//go:build !unix && !windows

package machine

// diskFree is not known on this system.
func diskFree(string) (int64, bool) { return 0, false }
