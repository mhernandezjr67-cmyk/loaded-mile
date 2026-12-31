package proc

import (
	"syscall"
	"unsafe"
)

var (
	kernel32   = syscall.NewLazyDLL("kernel32.dll")
	memoryInfo = kernel32.NewProc("K32GetProcessMemoryInfo")
	memoryAll  = kernel32.NewProc("GlobalMemoryStatusEx")
)

const canAsk = 0x1000 // PROCESS_QUERY_LIMITED_INFORMATION

// Memory is how much memory a program holds, in bytes. ok is false when it cannot be told.
func Memory(pid int) (n int64, ok bool) {
	h, err := syscall.OpenProcess(canAsk, false, uint32(pid))
	if err != nil {
		return 0, false
	}
	defer syscall.CloseHandle(h) //nolint:errcheck // only read
	var c struct {               // PROCESS_MEMORY_COUNTERS
		size, faults                                                          uint32
		peak, now, peakPaged, paged, peakNonPaged, nonPaged, pageFile, peakPF uintptr
	}
	c.size = uint32(unsafe.Sizeof(c))
	yes, _, _ := memoryInfo.Call(uintptr(h), uintptr(unsafe.Pointer(&c)), uintptr(c.size)) // #nosec G103 -- Windows wants the address of the answer
	return int64(c.now), yes != 0
}

// AllMemory is what this computer has. 0 means unknown.
func AllMemory() int64 {
	var m struct { // MEMORYSTATUSEX
		size, load                                                   uint32
		all, free, allPage, freePage, allVirtual, freeVirtual, extra uint64
	}
	m.size = uint32(unsafe.Sizeof(m))
	if yes, _, _ := memoryAll.Call(uintptr(unsafe.Pointer(&m))); yes == 0 { // #nosec G103 -- as above
		return 0
	}
	return int64(m.all)
}

// FirstToGo has no meaning on Windows.
func FirstToGo(int) {}
