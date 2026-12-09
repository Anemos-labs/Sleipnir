//go:build darwin

package machine

import (
	"runtime"

	"golang.org/x/sys/unix"
)

// platformFacts asks the kernel (sysctl) for the release, the processor's name and the memory.
func platformFacts() (osName, cpu string, memory int64) {
	if v, err := unix.Sysctl("kern.osproductversion"); err == nil && v != "" {
		osName = "macOS " + clean(v)
	}
	if v, err := unix.Sysctl("machdep.cpu.brand_string"); err == nil {
		cpu = clean(v)
	}
	if n, err := unix.SysctlUint64("hw.memsize"); err == nil {
		memory = int64(n)
	}
	return osName, cpu, memory
}

// platformGPUs names the GPU of Apple silicon, which shares the machine's memory; an Intel Mac's is not looked up.
func platformGPUs(bool) []string {
	if runtime.GOARCH == "arm64" {
		return []string{"Apple silicon GPU (shares the machine's memory)"}
	}
	return nil
}
