package gui

import (
	"context"
	"fmt"
	"unsafe"

	"dvsplit/img"
	"golang.org/x/sys/windows"
)

const wholeWindowClick = true

// GoYUI has no public window icon or global keyboard shortcut API.
func installWindowHooks(w *wizard) error {
	const (
		wmKeyDown   = 0x0100
		wmButtonUp  = 0x0202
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
		return fmt.Errorf("find dvsplit window")
	}

	comctl32 := windows.NewLazySystemDLL("comctl32.dll")
	setSubclass := comctl32.NewProc("SetWindowSubclass")
	defSubclass := comctl32.NewProc("DefSubclassProc")
	removeSubclass := comctl32.NewProc("RemoveWindowSubclass")
	icon, _, err := user32.NewProc("CreateIconFromResourceEx").Call(uintptr(unsafe.Pointer(&img.Icon[0])), uintptr(len(img.Icon)), 1, 0x30000, 64, 64, 0)
	if icon != 0 {
		for _, size := range []uintptr{0, 1} {
			user32.NewProc("SendMessageW").Call(hwnd, 0x80, size, icon)
		}
	}
	getClient := user32.NewProc("GetClientRect")
	dpi := user32.NewProc("GetDpiForWindow")
	var callback uintptr
	callback = windows.NewCallback(func(window, msg, wparam, lparam, _, _ uintptr) uintptr {
		switch msg {
		case wmKeyDown:
			if wparam == 27 && w.cancel != nil {
				w.stop()
				return 0
			}
		case wmButtonUp:
			if w.accepting() {
				var bounds windows.Rect
				getClient.Call(window, uintptr(unsafe.Pointer(&bounds)))
				scale, _, _ := dpi.Call(window)
				if int32(int16(lparam>>16)) < bounds.Bottom-int32(64*scale/96) {
					_ = w.desktop.Post(context.Background(), w.browse)
				}
			}
		case wmNCDestroy:
			if icon != 0 {
				user32.NewProc("DestroyIcon").Call(icon)
			}
			removeSubclass.Call(window, callback, subclassID)
		}
		result, _, _ := defSubclass.Call(window, msg, wparam, lparam)
		return result
	})
	ok, _, _ := setSubclass.Call(hwnd, callback, subclassID, 0)
	if ok == 0 {
		return fmt.Errorf("attach dvsplit shortcuts")
	}
	if icon == 0 {
		return fmt.Errorf("create window icon: %w", err)
	}
	return nil
}
