package main

import (
	"fmt"
	"os"

	"github.com/egoist/mygo"
)

func main() {
	// Acquire the single-instance lock before initializing QuickStashData so a
	// duplicate launch never contends on SQLite or daily log files.
	if !mygo.App.RequestSingleInstanceLock() {
		return
	}

	if err := runApp(); err != nil {
		fmt.Fprintf(os.Stderr, "quickstash fatal error: %v\n", err)
		os.Exit(1)
	}
}
