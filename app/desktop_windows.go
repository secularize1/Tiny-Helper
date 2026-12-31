//go:build windows

package main

import (
	"errors"
	"fmt"
	webview "github.com/jchv/go-webview2"
	"github.com/jchv/go-webview2/webviewloader"
	"golang.org/x/sys/windows"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"syscall"
	"unsafe"
)

func launchUI(url, dir string, smoke bool, updateExit <-chan struct{}, receipt string) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	releasePresence := installerPresence()
	defer releasePresence()
	// The single-file app must not pick up an unrelated WebView2Loader DLL
	// from PATH, the download folder or the current working directory.
	// Restrict process-wide implicit DLL lookup to the trusted system folder;
	// WebView2's installed runtime is opened by the SDK using its own path.
	kernel := windows.NewLazySystemDLL("kernel32.dll")
	const loadLibrarySearchSystem32 = 0x00000800
	setDirs := kernel.NewProc("SetDefaultDllDirectories")
	if err := setDirs.Find(); err != nil {
		return fmt.Errorf("configure standalone DLL lookup: %w", err)
	}
	if ok, _, err := setDirs.Call(loadLibrarySearchSystem32); ok == 0 {
		return fmt.Errorf("configure standalone DLL lookup: %w", err)
	}
	diskLoader := func() string {
		name, _ := windows.UTF16PtrFromString("WebView2Loader.dll")
		h, _, _ := kernel.NewProc("GetModuleHandleW").Call(uintptr(unsafe.Pointer(name)))
		if h == 0 {
			return ""
		}
		var path [32768]uint16
		n, _, _ := kernel.NewProc("GetModuleFileNameW").Call(h, uintptr(unsafe.Pointer(&path[0])), uintptr(len(path)))
		if n == 0 || n >= uintptr(len(path)) {
			return "(disk module path unavailable)"
		}
		return windows.UTF16ToString(path[:n])
	}
	if installed, err := webviewloader.GetInstalledVersion(); err != nil || installed == "" {
		if smoke {
			return fmt.Errorf("WebView2 runtime discovery failed: version=%q error=%v", installed, err)
		}
		return errors.New("未发现 Microsoft WebView2 Runtime。请安装官方 Evergreen Runtime 后重新打开 Tiny Helper；不会启动 Edge 浏览器。")
	}
	if smoke {
		if path := diskLoader(); path != "" {
			return fmt.Errorf("runtime discovery used disk-loaded SDK DLL: %s", path)
		}
		fmt.Println("WebView2 discovery used the embedded SDK loader")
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
	w := webview.NewWithOptions(webview.WebViewOptions{Debug: false, DataPath: filepath.Join(dir, "WebView"), AutoFocus: true, WindowOptions: webview.WindowOptions{Title: "Tiny Helper", Width: width, Height: height, Center: true, IconId: 2}})
	if w == nil {
		return errors.New("无法初始化桌面窗口。请确认已安装 Microsoft WebView2 Runtime（无需打开 Edge 浏览器）。")
	}
	defer w.Destroy()
	if !smoke {
		if err := syncInstalledDisplayVersion(); err != nil {
			fmt.Println(err)
		}
	}
	dialogOwner.Store(uintptr(w.Window()))
	defer dialogOwner.Store(0)
	installDPIResize(uintptr(w.Window()))
	// Verify the exact numeric version separately from the human-facing
	// candidate label, while still requiring the expected rendered UI.
	versionLabel := version
	if releaseChannel == "candidate" {
		versionLabel += " RC"
	}
	// CI starts the actual GUI executable in an otherwise empty directory.
	passed := false
	if smoke {
		if path := diskLoader(); path != "" {
			return fmt.Errorf("window initialization used disk-loaded SDK DLL: %s", path)
		}
		// Verify the native class is actually showing the embedded brand icon.
		var module windows.Handle
		if err := windows.GetModuleHandleEx(0, nil, &module); err != nil {
			return err
		}
		const imageIcon = 1
		const sharedDefaultSize = 0x8000 | 0x0040
		expected, _, _ := user32.NewProc("LoadImageW").Call(uintptr(module), 2, imageIcon, 0, 0, sharedDefaultSize)
		actual, _, _ := user32.NewProc("GetClassLongPtrW").Call(uintptr(w.Window()), ^uintptr(13)) // GCLP_HICON=-14
		if expected == 0 || actual != expected {
			return errors.New("embedded native application icon did not load")
		}
		fmt.Println("Verified embedded native hummingbird icon")
		// Only the explicit self-test mode exposes this harmless completion
		// callback. The normal app never injects this binding.
		if err := w.Bind("tinyPackageReady", func(ok bool) {
			passed = ok
			w.Dispatch(w.Terminate)
		}); err != nil {
			return err
		}
		w.Init(`window.addEventListener('DOMContentLoaded', async () => {
		  try {
		    for (let i=0;i<180;i++) {
		      if (document.querySelector('#provider option') && document.querySelector('#version')?.dataset.version === ` + strconv.Quote(version) + ` && document.querySelector('#version')?.textContent === ` + strconv.Quote(versionLabel) + `) {
		        const r=await fetch('/api/licenses',{headers:{'X-Tiny-Token':sessionStorage.getItem('tiny-token')||''}});
		        const text=await r.text();
		        const mark=document.querySelector('.brand-mark');
		        const src=mark && getComputedStyle(mark).backgroundImage.slice(5,-2);
		        const icon=new Image();icon.src=src||'';await icon.decode();
		        const separated=document.querySelector('#workspaceDialog #workspaceDraft') && !document.querySelector('#workspaceDialog #context') && document.querySelector('#modelPanel #context') && document.querySelector('#agentPanel #steps');
				        const stateResponse=await fetch('/api/state',{headers:{'X-Tiny-Token':sessionStorage.getItem('tiny-token')||''}});
				        const fresh=await stateResponse.json();
				        const unconfigured=stateResponse.ok && fresh.onboardingPending===true && document.querySelector('#onboarding')?.open && fresh.profiles.length===0 && !fresh.config.profileID && !fresh.config.model && document.querySelector('#provider').value==='' && document.querySelector('#model').value==='' && getComputedStyle(document.querySelector('#setupConnection')).display!=='none';
		        window.tinyPackageReady(!!separated && unconfigured && icon.naturalWidth===128 && icon.naturalHeight===128 && r.ok && text.includes('===== WebView2Loader.txt =====') && text.includes('Microsoft Corporation') && text.includes('===== markdown-it.txt ====='));
		        return;
		      }
		      await new Promise(resolve=>setTimeout(resolve,100));
		    }
		  } catch(e) {}
		  window.tinyPackageReady(false);
		});`)
	}
	if receipt != "" {
		// Native WebView creation returned successfully; now wait for the
		// local frontend to hydrate before releasing the previous executable.
		if err := w.Bind("tinyUpdateReady", func() {
			if err := writeUpdateReceipt(receipt); err != nil {
				fmt.Println(err)
			}
		}); err != nil {
			return err
		}
		w.Init(`window.addEventListener('DOMContentLoaded', async () => {
		  for (let i=0;i<180;i++) {
		    if (document.querySelector('#provider option') && document.querySelector('#version')?.dataset.version === ` + strconv.Quote(version) + ` && document.querySelector('#version')?.textContent === ` + strconv.Quote(versionLabel) + `) {
		      window.tinyUpdateReady(); return;
		    }
		    await new Promise(resolve=>setTimeout(resolve,100));
		  }
		});`)
	}
	done := make(chan struct{})
	workerDone := make(chan struct{})
	defer func() { close(done); <-workerDone }()
	go func() {
		defer close(workerDone)
		select {
		case <-updateExit:
			w.Dispatch(w.Terminate)
		case <-done:
		}
	}()
	w.Navigate(url)
	w.Run()
	if smoke && !passed {
		return errors.New("standalone desktop did not render the expected app and embedded notices")
	}
	if smoke {
		if path := diskLoader(); path != "" {
			return fmt.Errorf("standalone page loaded an external SDK DLL: %s", path)
		}
	}
	if smoke {
		fmt.Println("Standalone WebView2 window, first-use onboarding with blank provider configuration and license bundle verified")
	}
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
