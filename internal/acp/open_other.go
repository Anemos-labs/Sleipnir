//go:build !unix

package acp

// openNoBlock adds nothing where O_NONBLOCK is not available.
const openNoBlock = 0
