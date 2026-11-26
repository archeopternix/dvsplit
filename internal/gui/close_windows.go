package gui

import (
	"fmt"
	"unsafe"

	"github.com/gogpu/gogpu"
	"golang.org/x/sys/windows"
)

// GoGPU v0.54.1 marks its Win32 window for shutdown before applying the close
// veto. Intercept WM_CLOSE on GoGPU's own window thread before that happens.
func installCloseHandler(_ *gogpu.Window, allowClose func() bool) error {
	const (
		wmClose     = 0x0010
		wmNCDestroy = 0x0082
		subclassID  = 1
	)
	user32 := windows.NewLazySystemDLL("user32.dll")
	enumWindows := user32.NewProc("EnumThreadWindows")
	getClass := user32.NewProc("GetClassNameW")
	var hwnd uintptr
	findWindow := windows.NewCallback(func(candidate, _ uintptr) uintptr {
		var class [64]uint16
		n, _, _ := getClass.Call(candidate, uintptr(unsafe.Pointer(&class[0])), uintptr(len(class)))
		if n > 0 && windows.UTF16ToString(class[:]) == "GoGPUWindow" {
			hwnd = candidate
			return 0
		}
		return 1
	})
	enumWindows.Call(uintptr(windows.GetCurrentThreadId()), findWindow, 0)
	if hwnd == 0 {
		return fmt.Errorf("find GoGPU window for close confirmation")
	}

	comctl32 := windows.NewLazySystemDLL("comctl32.dll")
	setSubclass := comctl32.NewProc("SetWindowSubclass")
	defSubclass := comctl32.NewProc("DefSubclassProc")
	removeSubclass := comctl32.NewProc("RemoveWindowSubclass")
	var callback uintptr
	callback = windows.NewCallback(func(window, msg, wparam, lparam, _, _ uintptr) uintptr {
		switch msg {
		case wmClose:
			if !allowClose() {
				return 0
			}
		case wmNCDestroy:
			removeSubclass.Call(window, callback, subclassID)
		}
		result, _, _ := defSubclass.Call(window, msg, wparam, lparam)
		return result
	})
	ok, _, _ := setSubclass.Call(hwnd, callback, subclassID, 0)
	if ok == 0 {
		return fmt.Errorf("attach GoGPU window close confirmation")
	}
	return nil
}
