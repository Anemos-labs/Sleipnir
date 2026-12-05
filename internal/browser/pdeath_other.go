//go:build unix && !linux

package browser

import "syscall"

// dieWithParent does nothing where the kernel cannot end a child with its parent; Close ends the browser.
func dieWithParent(*syscall.SysProcAttr) {}
