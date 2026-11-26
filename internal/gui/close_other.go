//go:build !windows

package gui

import "github.com/gogpu/gogpu"

func installCloseHandler(window *gogpu.Window, allowClose func() bool) error {
	window.SetOnClose(allowClose)
	return nil
}
