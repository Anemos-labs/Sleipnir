//go:build unix

package acp

import "syscall"

// openNoBlock opens a file without waiting: a FIFO is refused at once instead of holding the request.
const openNoBlock = syscall.O_NONBLOCK
