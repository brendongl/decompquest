package main

import (
	"fmt"
	"os"
	"syscall"
	"unsafe"
)

// fatalBox shows a message box: the Windows app has no console, so stderr would be invisible.
func fatalBox(msg string) {
	fmt.Fprintln(os.Stderr, msg)
	t, _ := syscall.UTF16PtrFromString("Spare Cycles")
	m, _ := syscall.UTF16PtrFromString(msg)
	syscall.NewLazyDLL("user32.dll").NewProc("MessageBoxW").Call(0, uintptr(unsafe.Pointer(m)), uintptr(unsafe.Pointer(t)), 0x10)
}
