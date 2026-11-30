package main

import (
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"
)

func effectiveCPUs() int { return runtime.NumCPU() }

func totalRAM() uint64 {
	out, _ := newCmd("sysctl", "-n", "hw.memsize").Output()
	n, _ := strconv.ParseUint(strings.TrimSpace(string(out)), 10, 64)
	return n
}

func diskSpace(p string) (free, total uint64, ok bool) {
	var s syscall.Statfs_t
	if syscall.Statfs(p, &s) != nil {
		return 0, 0, false
	}
	return s.Bavail * uint64(s.Bsize), s.Blocks * uint64(s.Bsize), true
}

var hidIdle = regexp.MustCompile(`"HIDIdleTime" = (\d+)`)

func userIdle() (time.Duration, bool) {
	out, err := newCmd("ioreg", "-c", "IOHIDSystem").Output()
	if err != nil {
		return 0, false
	}
	m := hidIdle.FindSubmatch(out)
	if m == nil {
		return 0, false
	}
	ns, _ := strconv.ParseInt(string(m[1]), 10, 64)
	return time.Duration(ns), true
}

func procUsageOS(roots []int) (float64, int64) { return 0, 0 }
