//go:build !unix

package workspace

import (
	"os"
)

// Non-Unix platforms: no /proc, no process groups. Liveness falls back to "assume
// alive" (never prune a tree we cannot prove is abandoned).

func pidExists(pid int) bool {
	if pid <= 0 {
		return false
	}
	p, err := os.FindProcess(pid)
	if err != nil {
		return false
	}
	_ = p
	return true
}

// procStart returns zero when process start-time inspection is unavailable on this platform.
func procStart(pid int) int64 { return 0 }

// chownLike leaves destination ownership unchanged on platforms without ownership copying.
func chownLike(dst string, fi os.FileInfo) {}
