package browser

import "syscall"

// dieWithParent has the kernel end the browser when the process that started it dies without closing it (a crash, a kill):
// a browser in a process group of its own would otherwise outlive the harness.
func dieWithParent(a *syscall.SysProcAttr) { a.Pdeathsig = syscall.SIGKILL }
