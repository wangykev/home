package main

import (
	"log"
	"os"
	"sync"
	"syscall"
	"unsafe"
)

var (
	setProcessInformation = syscall.NewLazyDLL("kernel32.dll").NewProc("SetProcessInformation")
	fullSpeedOnce         sync.Once
)

// fullSpeed keeps Windows from slowing down a program because it has no window.
// That made speech five times slower, on and off.
func fullSpeed(p *os.Process) {
	const (
		setInformation  = 0x0200
		powerThrottling = 4
	)
	h, err := syscall.OpenProcess(setInformation, false, uint32(p.Pid))
	if err == nil {
		defer syscall.CloseHandle(h)
		state := struct{ version, control, state uint32 }{1, 1, 0} // Take charge of execution speed, and don't throttle.
		if err = setProcessInformation.Find(); err == nil {
			var ok uintptr
			if ok, _, err = setProcessInformation.Call(uintptr(h), powerThrottling, uintptr(unsafe.Pointer(&state)), unsafe.Sizeof(state)); ok != 0 {
				return
			}
		}
	}
	fullSpeedOnce.Do(func() { log.Printf("Windows may slow down speech: %v", err) })
}
