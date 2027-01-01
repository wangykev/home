//go:build !windows

package main

import "os"

// fullSpeed is only needed on Windows.
func fullSpeed(*os.Process) {}

// endWithCore is only needed on Windows, where virtual mode runs.
func endWithCore(*os.Process) {}
