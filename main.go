package main

import (
	"fmt"
	"os"

	"github.com/egoist/mygo"
)

func main() {
	// `mygo generate` runs the binary with MYGO_GENERATE set just to inspect bound
	// Go types; skip the single-instance lock and filesystem/database bootstrap.
	if isBindingGenerationMode() {
		if err := runBindingsGenerate(); err != nil {
			fmt.Fprintf(os.Stderr, "quickstash generate error: %v\n", err)
			os.Exit(1)
		}
		return
	}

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
