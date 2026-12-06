//go:build !linux

package machine

import "errors"

// platformLimit has no hard limit to give outside Linux: the memory guard of the shell tool is all there is.
func platformLimit(want int64) ([]string, int64, error) {
	return nil, 0, errors.New("no hard memory limit on this system")
}
