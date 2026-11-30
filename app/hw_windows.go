package main

import (
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

func effectiveCPUs() int { return runtime.NumCPU() }

var (
	k32                   = syscall.NewLazyDLL("kernel32.dll")
	u32                   = syscall.NewLazyDLL("user32.dll")
	pGlobalMemoryStatusEx = k32.NewProc("GlobalMemoryStatusEx")
	pGetDiskFreeSpaceExW  = k32.NewProc("GetDiskFreeSpaceExW")
	pGetTickCount         = k32.NewProc("GetTickCount")
	pGetLastInputInfo     = u32.NewProc("GetLastInputInfo")
)

type memStatusEx struct {
	Length               uint32
	MemoryLoad           uint32
	TotalPhys            uint64
	AvailPhys            uint64
	TotalPageFile        uint64
	AvailPageFile        uint64
	TotalVirtual         uint64
	AvailVirtual         uint64
	AvailExtendedVirtual uint64
}

func totalRAM() uint64 {
	var m memStatusEx
	m.Length = uint32(unsafe.Sizeof(m))
	r, _, _ := pGlobalMemoryStatusEx.Call(uintptr(unsafe.Pointer(&m)))
	if r == 0 {
		return 0
	}
	return m.TotalPhys
}

func diskSpace(p string) (free, total uint64, ok bool) {
	ptr, err := syscall.UTF16PtrFromString(p)
	if err != nil {
		return 0, 0, false
	}
	var avail, tot, tfree uint64
	r, _, _ := pGetDiskFreeSpaceExW.Call(uintptr(unsafe.Pointer(ptr)), uintptr(unsafe.Pointer(&avail)),
		uintptr(unsafe.Pointer(&tot)), uintptr(unsafe.Pointer(&tfree)))
	if r == 0 {
		return 0, 0, false
	}
	return avail, tot, true
}

type lastInputInfo struct {
	Size uint32
	Time uint32
}

func userIdle() (time.Duration, bool) {
	var li lastInputInfo
	li.Size = uint32(unsafe.Sizeof(li))
	r, _, _ := pGetLastInputInfo.Call(uintptr(unsafe.Pointer(&li)))
	if r == 0 {
		return 0, false
	}
	now, _, _ := pGetTickCount.Call()
	return time.Duration(uint32(now)-li.Time) * time.Millisecond, true
}

// procUsageOS: memory of our process trees on Windows via tasklist (CPU not sampled here).
func procUsageOS(roots []int) (float64, int64) {
	var rss int64
	for _, pid := range roots {
		out, err := newCmd("tasklist", "/fi", "PID eq "+strconv.Itoa(pid), "/fo", "csv", "/nh").Output()
		if err != nil {
			continue
		}
		f := strings.Split(string(out), "\",\"")
		if len(f) >= 5 {
			s := strings.NewReplacer(",", "", ".", "", " K", "", "\"", "", "\r", "", "\n", "").Replace(f[4])
			kb, _ := strconv.ParseInt(strings.TrimSpace(s), 10, 64)
			rss += kb * 1024
		}
	}
	return 0, rss
}
