// Command dvsplit scans and splits DV AVI and HDV MPEG transport recordings.
// Use scan to preview the export and split to write and verify scenes.
// Both commands accept --pattern to format output stems. The CLI defaults to
// <name>_000 and chooses the extension from the source format.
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
