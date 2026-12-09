//go:build windows

package machine

import (
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// platformFacts reads the processor's name from the registry and the memory from the system.
func platformFacts() (osName, cpu string, memory int64) {
	osName = "Windows"
	if k, err := registry.OpenKey(registry.LOCAL_MACHINE, `HARDWARE\DESCRIPTION\System\CentralProcessor\0`, registry.QUERY_VALUE); err == nil {
		if v, _, err := k.GetStringValue("ProcessorNameString"); err == nil {
			cpu = clean(v)
		}
		k.Close()
	}
	ms := memoryStatusEx{}
	ms.length = uint32(unsafe.Sizeof(ms))
	if r, _, _ := globalMemoryStatusEx.Call(uintptr(unsafe.Pointer(&ms))); r != 0 {
		memory = int64(ms.totalPhys)
	}
	return osName, cpu, memory
}

// memoryStatusEx is the system's MEMORYSTATUSEX.
type memoryStatusEx struct {
	length, memoryLoad                                 uint32
	totalPhys, availPhys, totalPageFile, availPageFile uint64
	totalVirtual, availVirtual, availExtendedVirtual   uint64
}

// globalMemoryStatusEx is kernel32's GlobalMemoryStatusEx, which x/sys/windows does not wrap.
var globalMemoryStatusEx = windows.NewLazySystemDLL("kernel32.dll").NewProc("GlobalMemoryStatusEx")

// platformGPUs has nothing beyond nvidia-smi on Windows.
func platformGPUs(bool) []string { return nil }

// diskFree is the space free to this user on the volume that holds dir.
func diskFree(dir string) (int64, bool) {
	p, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		return 0, false
	}
	var free, total, all uint64
	if windows.GetDiskFreeSpaceEx(p, &free, &total, &all) != nil {
		return 0, false
	}
	return int64(free), true
}
