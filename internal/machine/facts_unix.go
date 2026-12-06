//go:build unix

package machine

import "golang.org/x/sys/unix"

// diskFree is the space free to this user on the file system that holds dir.
func diskFree(dir string) (int64, bool) {
	var st unix.Statfs_t
	if unix.Statfs(dir, &st) != nil {
		return 0, false
	}
	return int64(st.Bavail) * int64(st.Bsize), true
}
