package disk

import (
	"syscall"
	"unsafe"
)

var getSpace = syscall.NewLazyDLL("kernel32.dll").NewProc("GetDiskFreeSpaceExW")

func space(dir string) (total, free int64, err error) {
	p, err := syscall.UTF16PtrFromString(dir)
	if err != nil {
		return 0, 0, err
	}
	var avail, all uint64
	if ok, _, e := getSpace.Call(uintptr(unsafe.Pointer(p)), uintptr(unsafe.Pointer(&avail)), uintptr(unsafe.Pointer(&all)), 0); ok == 0 {
		return 0, 0, e
	}
	return int64(all), int64(avail), nil
}
