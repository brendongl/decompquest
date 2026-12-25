package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"unsafe"
)

var (
	pCreateJobObjectW         = k32.NewProc("CreateJobObjectW")
	pSetInformationJobObject  = k32.NewProc("SetInformationJobObject")
	pAssignProcessToJobObject = k32.NewProc("AssignProcessToJobObject")
	pOpenProcess              = k32.NewProc("OpenProcess")
	pTerminateJobObject       = k32.NewProc("TerminateJobObject")
)

const (
	belowNormalPriority = 0x00004000
	createNoWindow      = 0x08000000
)

type ioCounters struct{ a, b, c, d, e, f uint64 }
type basicLimit struct {
	PerProcessUserTimeLimit int64
	PerJobUserTimeLimit     int64
	LimitFlags              uint32
	MinimumWorkingSetSize   uintptr
	MaximumWorkingSetSize   uintptr
	ActiveProcessLimit      uint32
	Affinity                uintptr
	PriorityClass           uint32
	SchedulingClass         uint32
}
type extLimit struct {
	Basic                 basicLimit
	Io                    ioCounters
	ProcessMemoryLimit    uintptr
	JobMemoryLimit        uintptr
	PeakProcessMemoryUsed uintptr
	PeakJobMemoryUsed     uintptr
}
type cpuRate struct {
	ControlFlags uint32
	CpuRate      uint32
}

var (
	jobMu sync.Mutex
	jobs  = map[int]uintptr{}
)

func newJob() uintptr {
	h, _, _ := pCreateJobObjectW.Call(0, 0)
	if h == 0 {
		return 0
	}
	l := currentLimits()
	var e extLimit
	e.Basic.LimitFlags = 0x2000 // KILL_ON_JOB_CLOSE: closing the job ends every leftover child
	if l.RAMBytes > 256<<20 {
		e.Basic.LimitFlags |= 0x200 // JOB_MEMORY
		e.JobMemoryLimit = uintptr(l.RAMBytes)
	}
	pSetInformationJobObject.Call(h, 9, uintptr(unsafe.Pointer(&e)), unsafe.Sizeof(e))
	// CPU hard cap: rate is in 1/100 of a percent of the whole machine.
	c := cpuRate{ControlFlags: 0x1 | 0x4, CpuRate: uint32(l.CPUPct * 100)}
	pSetInformationJobObject.Call(h, 15, uintptr(unsafe.Pointer(&c)), unsafe.Sizeof(c))
	return h
}

func prepareCmdOS(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: belowNormalPriority | createNoWindow, HideWindow: true}
	if cmd.Env == nil && strings.EqualFold(filepath.Base(cmd.Path), "powershell.exe") {
		// Started from a PowerShell 7 window, we inherit its module list, and the built-in Windows
		// PowerShell then cannot find its own basic commands. Without the variable it uses its own list.
		for _, e := range os.Environ() {
			if !strings.HasPrefix(strings.ToUpper(e), "PSMODULEPATH=") {
				cmd.Env = append(cmd.Env, e)
			}
		}
	}
}

// afterStart puts the new process (and its future children) into our limited job.
func afterStart(cmd *exec.Cmd) {
	if cmd.Process == nil {
		return
	}
	j := newJob()
	if j == 0 {
		return
	}
	ph, _, _ := pOpenProcess.Call(0x1F0FFF, 0, uintptr(cmd.Process.Pid))
	if ph != 0 {
		pAssignProcessToJobObject.Call(j, ph)
		syscall.CloseHandle(syscall.Handle(ph))
	}
	jobMu.Lock()
	jobs[cmd.Process.Pid] = j
	jobMu.Unlock()
}

// afterWait closes the process's job, which also ends any children it left behind.
func afterWait(cmd *exec.Cmd) {
	if cmd.Process == nil {
		return
	}
	jobMu.Lock()
	j := jobs[cmd.Process.Pid]
	delete(jobs, cmd.Process.Pid)
	jobMu.Unlock()
	if j != 0 {
		syscall.CloseHandle(syscall.Handle(j))
	}
}

func killTree(cmd *exec.Cmd) {
	if cmd.Process == nil {
		return
	}
	jobMu.Lock()
	j := jobs[cmd.Process.Pid]
	ended := j != 0
	if ended {
		r, _, _ := pTerminateJobObject.Call(j, 1)
		ended = r != 0
	}
	jobMu.Unlock()
	if !ended {
		_ = newCmd("taskkill", "/T", "/F", "/PID", itoa(cmd.Process.Pid)).Run()
	}
}

func itoa(i int) string { return strconv.Itoa(i) }
