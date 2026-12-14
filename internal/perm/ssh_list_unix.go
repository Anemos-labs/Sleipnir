//go:build linux || darwin

package perm

import "golang.org/x/sys/unix"

// regularHostList checks a validated basename without listing the directory
// or following a link at either the directory or the leaf.
func regularHostList(dir, base string) bool {
	fd, err := unix.Open(dir, hostSearchFlag|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return false
	}
	defer unix.Close(fd)
	var st unix.Stat_t
	return unix.Fstatat(fd, base, &st, unix.AT_SYMLINK_NOFOLLOW) == nil && st.Mode&unix.S_IFMT == unix.S_IFREG
}
