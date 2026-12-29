package main

import (
	"fmt"
	"os"
)

// fatalBox shows a message box: the Windows app has no console, so stderr would be invisible.
func fatalBox(msg string) {
	fmt.Fprintln(os.Stderr, msg)
	messageBox(msg, 0x10)
}
