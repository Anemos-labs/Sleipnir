//go:build !linux

package browser

// groupRSS cannot be read on this system: the memory watchdog does nothing.
func groupRSS(int) (int64, bool) { return 0, false }
