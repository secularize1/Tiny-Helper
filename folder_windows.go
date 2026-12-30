//go:build windows

package main

import (
	"errors"
	"golang.org/x/sys/windows"
	"runtime"
	"sync/atomic"
	"unsafe"
)

var dialogOwner atomic.Uintptr

func selectFolder() (string, error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	ole := windows.NewLazySystemDLL("ole32.dll")
	shell := windows.NewLazySystemDLL("shell32.dll")
	init := ole.NewProc("CoInitializeEx")
	uninit := ole.NewProc("CoUninitialize")
	free := ole.NewProc("CoTaskMemFree")
	hr, _, _ := init.Call(0, 2) // COINIT_APARTMENTTHREADED
	if uint32(hr) != 0 && uint32(hr) != 1 {
		return "", errors.New("无法初始化 Windows 文件夹选择器")
	}
	defer uninit.Call()
	type browseInfo struct {
		Owner       uintptr
		Root        uintptr
		DisplayName *uint16
		Title       *uint16
		Flags       uint32
		Callback    uintptr
		Param       uintptr
		Image       int32
	}
	title, _ := windows.UTF16PtrFromString("选择 Tiny Helper 工作目录")
	var display [260]uint16
	info := browseInfo{Owner: dialogOwner.Load(), DisplayName: &display[0], Title: title, Flags: 0x0051}
	browse := shell.NewProc("SHBrowseForFolderW")
	pidl, _, _ := browse.Call(uintptr(unsafe.Pointer(&info)))
	if pidl == 0 {
		return "", nil
	} // cancelled
	defer free.Call(pidl)
	var path [32768]uint16
	ok, _, _ := shell.NewProc("SHGetPathFromIDListW").Call(pidl, uintptr(unsafe.Pointer(&path[0])))
	if ok == 0 {
		return "", errors.New("所选位置不是普通文件夹")
	}
	return windows.UTF16ToString(path[:]), nil
}
