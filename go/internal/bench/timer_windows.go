package main

import (
	"syscall"
	"unsafe"
)

// Match Stopwatch's high-resolution clock. On Windows the resolution of
// time.Since can be coarser than an entire serialization sample.
var (
	kernel         = syscall.NewLazyDLL("kernel32.dll")
	counter        = kernel.NewProc("QueryPerformanceCounter")
	ticksPerSecond = readCounter(kernel.NewProc("QueryPerformanceFrequency"))
)

func readCounter(proc *syscall.LazyProc) int64 {
	var value int64
	if ok, _, err := proc.Call(uintptr(unsafe.Pointer(&value))); ok == 0 {
		panic(err)
	}
	return value
}
func ticks() int64 { return readCounter(counter) }
