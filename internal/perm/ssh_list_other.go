//go:build !linux && !darwin

package perm

import "os"

// regularHostList checks a validated basename relative to the SSH directory.
func regularHostList(dir, base string) bool {
	r, err := os.OpenRoot(dir)
	if err != nil {
		return false
	}
	defer r.Close()
	fi, err := r.Lstat(base)
	return err == nil && fi.Mode().IsRegular()
}
