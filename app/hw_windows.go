package main

import (
	"runtime"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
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

var (
	usageMu   sync.Mutex
	usageAt   time.Time
	usageCPU  = map[uintptr]int64{} // job handle -> CPU time used so far, in 100 ns
	usageLast struct {
		cpu float64
		rss int64
	}
	pGetProcessMemoryInfo = k32.NewProc("K32GetProcessMemoryInfo")
)

type jobAccounting struct {
	TotalUserTime, TotalKernelTime, PeriodUserTime, PeriodKernelTime int64
	PageFaults, Processes, Active, Terminated                        uint32
}
type jobProcessList struct {
	Assigned, Listed uint32
	IDs              [512]uintptr
}
type processMemory struct {
	Size, PageFaults                                               uint32
	PeakWorkingSet, WorkingSet, PeakPagedPool, PagedPool           uintptr
	PeakNonPagedPool, NonPagedPool, PagefileUsage, PeakPagefileUse uintptr
}

// procUsageOS reads CPU % (of the whole machine) and memory for our jobs, which hold every process we
// started and everything those started. The dashboard polls this, so answers are reused for a second.
func procUsageOS(roots []int) (float64, int64) {
	usageMu.Lock()
	defer usageMu.Unlock()
	now := time.Now()
	elapsed := now.Sub(usageAt)
	if elapsed < time.Second {
		return usageLast.cpu, usageLast.rss
	}
	var used, rss int64
	seen := map[uintptr]int64{}
	jobMu.Lock()
	for _, pid := range roots {
		j := jobs[pid]
		if j == 0 {
			continue
		}
		var a jobAccounting
		if windows.QueryInformationJobObject(windows.Handle(j), 1, uintptr(unsafe.Pointer(&a)), uint32(unsafe.Sizeof(a)), nil) == nil {
			seen[j] = a.TotalUserTime + a.TotalKernelTime
			used += seen[j] - usageCPU[j]
		}
		var list jobProcessList
		if windows.QueryInformationJobObject(windows.Handle(j), 3, uintptr(unsafe.Pointer(&list)), uint32(unsafe.Sizeof(list)), nil) != nil {
			continue
		}
		for _, id := range list.IDs[:min(int(list.Listed), len(list.IDs))] {
			h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(id))
			if err != nil {
				continue
			}
			var m processMemory
			m.Size = uint32(unsafe.Sizeof(m))
			if r, _, _ := pGetProcessMemoryInfo.Call(uintptr(h), uintptr(unsafe.Pointer(&m)), uintptr(m.Size)); r != 0 {
				rss += int64(m.WorkingSet)
			}
			windows.CloseHandle(h)
		}
	}
	jobMu.Unlock()
	cpu := 0.0
	if !usageAt.IsZero() && used > 0 {
		cpu = min(100, float64(used)*100/float64(elapsed.Nanoseconds()/100)/float64(effectiveCPUs()))
	}
	usageAt, usageCPU = now, seen
	usageLast.cpu, usageLast.rss = cpu, rss
	return cpu, rss
}
