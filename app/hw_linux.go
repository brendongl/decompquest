package main

import (
	"math"
	"os"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"
)

func totalRAM() uint64 {
	// cgroup v2 exposes the container's hard limit. Prefer it over host MemTotal so
	// Docker users see and budget against the memory actually available to this app.
	if b, err := os.ReadFile("/sys/fs/cgroup/memory.max"); err == nil {
		if n, err := strconv.ParseUint(strings.TrimSpace(string(b)), 10, 64); err == nil && n > 0 && n < 1<<60 {
			return n
		}
	}
	b, _ := os.ReadFile("/proc/meminfo")
	for _, ln := range strings.Split(string(b), "\n") {
		if strings.HasPrefix(ln, "MemTotal:") {
			f := strings.Fields(ln)
			if len(f) >= 2 {
				kb, _ := strconv.ParseUint(f[1], 10, 64)
				return kb * 1024
			}
		}
	}
	return 0
}

func effectiveCPUs() int {
	b, err := os.ReadFile("/sys/fs/cgroup/cpu.max")
	if err == nil {
		f := strings.Fields(string(b))
		if len(f) == 2 && f[0] != "max" {
			quota, qerr := strconv.ParseFloat(f[0], 64)
			period, perr := strconv.ParseFloat(f[1], 64)
			if qerr == nil && perr == nil && quota > 0 && period > 0 {
				return max(1, int(math.Ceil(quota/period)))
			}
		}
	}
	return runtime.NumCPU()
}

func diskSpace(p string) (free, total uint64, ok bool) {
	var s syscall.Statfs_t
	if syscall.Statfs(p, &s) != nil {
		return 0, 0, false
	}
	return s.Bavail * uint64(s.Bsize), s.Blocks * uint64(s.Bsize), true
}

// userIdle returns how long since the last keyboard/mouse input; ok=false when unknown (headless).
func userIdle() (time.Duration, bool) {
	if out, err := newCmd("xprintidle").Output(); err == nil {
		ms, err := strconv.ParseInt(strings.TrimSpace(string(out)), 10, 64)
		if err == nil {
			return time.Duration(ms) * time.Millisecond, true
		}
	}
	out, err := newCmd("gdbus", "call", "--session", "--dest", "org.gnome.Mutter.IdleMonitor",
		"--object-path", "/org/gnome/Mutter/IdleMonitor/Core", "--method", "org.gnome.Mutter.IdleMonitor.GetIdletime").Output()
	if err == nil {
		s := strings.Trim(strings.TrimSpace(string(out)), "(),")
		s = strings.TrimPrefix(s, "uint64 ")
		if ms, err := strconv.ParseInt(strings.TrimSpace(s), 10, 64); err == nil {
			return time.Duration(ms) * time.Millisecond, true
		}
	}
	return 0, false
}

func procUsageOS(roots []int) (float64, int64) { return 0, 0 }
