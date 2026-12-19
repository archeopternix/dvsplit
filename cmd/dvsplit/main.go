// Command dvsplit scans and splits DV AVI and HDV MPEG transport recordings.
// Use scan to preview the export and split to write and verify scenes.
// Both commands accept --pattern to format output stems. The CLI defaults to
// <name>_000 and chooses the extension from the source format.
//
// With --json, stdout carries the result. Progress and errors go to stderr.
// Scenes are numbered from one. Frame ranges start at zero and exclude the
// end frame. Scan includes inspection details and marks each scene as planned.
// Split reports written, failed, or not_started for each scene. Only written
// scenes have passed verification.
//
// Argument, input inspection, and preflight errors produce no JSON result.
// An export failure returns a partial result with the error and a nonzero
// exit status. Check the exit status even when stdout contains valid JSON.
package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := run(ctx, os.Args[1:], os.Stdout, os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, "dvsplit:", err)
		os.Exit(1)
	}
}
