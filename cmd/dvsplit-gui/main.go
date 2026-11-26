// Command dvsplit-gui opens the native desktop interface for lossless scene
// splitting. Build it on Windows with build.cmd and launch dvsplit-gui.exe.
package main

import (
	"log"

	"dvsplit/internal/gui"
)

func main() {
	if err := gui.Run(); err != nil {
		log.Fatal(err)
	}
}
