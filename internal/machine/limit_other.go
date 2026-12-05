//go:build !linux

package machine

import "errors"

// platformLimit has no hard limit to give outside Linux: the memory guard of the shell tool is all there is.
func platformLimit(ceiling, perCmd int64) ([]string, error) {
	return nil, errors.New("no hard memory limit on this system")
}
