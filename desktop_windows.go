//go:build windows

package main

import (
	"errors"
	webview "github.com/jchv/go-webview2"
	"github.com/jchv/go-webview2/webviewloader"
	"golang.org/x/sys/windows"
	"os/exec"
	"path/filepath"
	"runtime"
	"syscall"
	"unsafe"
)

func launchUI(url, dir string) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if version, err := webviewloader.GetInstalledVersion(); err != nil || version == "" {
		return errors.New("未发现 Microsoft WebView2 Runtime。请安装官方 Evergreen Runtime 后重新打开 Tiny Helper；不会启动 Edge 浏览器。")
	}
	// The executable manifest requests PerMonitorV2 DPI awareness before
	// any HWND exists. Also set an explicit per-monitor awareness context on
	// the locked UI thread as a fallback for source-only builds.
	user32 := windows.NewLazySystemDLL("user32.dll")
	threadDPI := user32.NewProc("SetThreadDpiAwarenessContext")
	if threadDPI.Find() == nil {
		threadDPI.Call(^uintptr(3))
	}
	dpi := uintptr(96)
	getDPI := user32.NewProc("GetDpiForSystem")
	if getDPI.Find() == nil {
		if d, _, _ := getDPI.Call(); d > 0 {
			dpi = d
		}
	}
	metrics := user32.NewProc("GetSystemMetrics")
	sw, _, _ := metrics.Call(0)
	sh, _, _ := metrics.Call(1)
	width, height := desktopSize(uint(dpi), uint(sw), uint(sh))
	w := webview.NewWithOptions(webview.WebViewOptions{Debug: false, DataPath: filepath.Join(dir, "WebView"), AutoFocus: true, WindowOptions: webview.WindowOptions{Title: "Tiny Helper", Width: width, Height: height, Center: true}})
	if w == nil {
		return errors.New("无法初始化桌面窗口。请确认已安装 Microsoft WebView2 Runtime（无需打开 Edge 浏览器）。")
	}
	defer w.Destroy()
	dialogOwner.Store(uintptr(w.Window()))
	defer dialogOwner.Store(0)
	installDPIResize(uintptr(w.Window()))
	w.Navigate(url)
	w.Run()
	return nil
}
func showFatal(text string) {
	title, _ := windows.UTF16PtrFromString("Tiny Helper")
	msg, _ := windows.UTF16PtrFromString(text)
	windows.NewLazySystemDLL("user32.dll").NewProc("MessageBoxW").Call(0, uintptr(unsafe.Pointer(msg)), uintptr(unsafe.Pointer(title)), 0x10)
}
func configureCommand(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
}

// The native parent has to use Windows' recommended physical rectangle when
// moved between monitors of differing scaling. WebView2 resizes on WM_SIZE.
func installDPIResize(hwnd uintptr) {
	if hwnd == 0 {
		return
	}
	user := windows.NewLazySystemDLL("user32.dll")
	ctl := windows.NewLazySystemDLL("comctl32.dll")
	set := ctl.NewProc("SetWindowSubclass")
	def := ctl.NewProc("DefSubclassProc")
	remove := ctl.NewProc("RemoveWindowSubclass")
	if set.Find() != nil || def.Find() != nil || remove.Find() != nil {
		return
	}
	pos := user.NewProc("SetWindowPos")
	type rect struct{ Left, Top, Right, Bottom int32 }
	var callback uintptr
	callback = windows.NewCallback(func(hwnd uintptr, msg uint32, wparam, lparam, id, data uintptr) uintptr {
		if msg == 0x02E0 && lparam != 0 {
			r := (*rect)(unsafe.Pointer(lparam))
			pos.Call(hwnd, 0, uintptr(r.Left), uintptr(r.Top), uintptr(r.Right-r.Left), uintptr(r.Bottom-r.Top), 0x0014)
		}
		if msg == 0x0082 {
			remove.Call(hwnd, callback, id)
		}
		result, _, _ := def.Call(hwnd, uintptr(msg), wparam, lparam)
		return result
	})
	set.Call(hwnd, callback, 1, 0)
}
