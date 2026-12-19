// Command dvsplit-gui opens the native desktop interface for lossless scene
// splitting. Build it on Windows with build.cmd and launch dvsplit-gui.exe.
package main

//go:generate go run github.com/tc-hib/go-winres@v0.3.3 simply --arch amd64 --manifest none --icon ../../img/dvsplit-icon.png --out rsrc

import (
	"log"

	"dvsplit/internal/gui"
)

func main() {
	if err := gui.Run(); err != nil {
		log.Fatal(err)
	}
}
