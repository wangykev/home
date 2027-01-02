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

var job struct {
	once   sync.Once
	handle uintptr
	err    error
}

// endWithCore makes Windows close a program when Core ends, even if Core is
// killed. Core holds the only handle to the job, and Windows closes that.
func endWithCore(p *os.Process) {
	const (
		terminate, setQuota = 0x0001, 0x0100
		extendedLimits      = 9
		killOnClose         = 0x2000
	)
	kernel := syscall.NewLazyDLL("kernel32.dll")
	job.once.Do(func() {
		if job.handle, _, job.err = kernel.NewProc("CreateJobObjectW").Call(0, 0); job.handle == 0 {
			return
		}
		limits := struct { // JOBOBJECT_EXTENDED_LIMIT_INFORMATION
			processTime, jobTime int64
			flags                uint32
			minSet, maxSet       uintptr
			processes            uint32
			affinity             uintptr
			priority, scheduling uint32
			io                   [6]uint64
			memory               [4]uintptr
		}{flags: killOnClose}
		ok, _, err := kernel.NewProc("SetInformationJobObject").Call(job.handle, extendedLimits, uintptr(unsafe.Pointer(&limits)), unsafe.Sizeof(limits))
		if job.err = nil; ok == 0 {
			job.err = err
		}
	})
	err := job.err
	if err == nil {
		var h syscall.Handle
		if h, err = syscall.OpenProcess(terminate|setQuota, false, uint32(p.Pid)); err == nil {
			defer syscall.CloseHandle(h)
			var ok uintptr
			if ok, _, err = kernel.NewProc("AssignProcessToJobObject").Call(job.handle, uintptr(h)); ok != 0 {
				return
			}
		}
	}
	log.Printf("A speech program may stay open after Core ends: %v", err)
}
