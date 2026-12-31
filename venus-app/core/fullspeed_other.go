//go:build !windows

package main

import "os"

// fullSpeed is only needed on Windows.
func fullSpeed(*os.Process) {}
