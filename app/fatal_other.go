//go:build !windows

package main

import (
	"fmt"
	"os"
)

func fatalBox(msg string) { fmt.Fprintln(os.Stderr, msg) }
