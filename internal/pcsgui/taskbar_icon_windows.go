//go:build windows

// 任务栏图标修复：主窗口是 Edge/Chrome 的 --app 窗口（内嵌页面），
// 它的任务栏按钮图标来自**网页 favicon**，Chromium 会把 favicon 缩放到任务栏
// 需要的尺寸（100% DPI ≈ 32px、150% ≈ 48px、200% ≈ 64px），小尺寸位图一放大就糊，
// 而且这条缩放链我们控制不了。
//
// 解法：绕开 favicon，直接给浏览器窗口设置原生 HICON。
//  1. 从内嵌的多分辨率 ICO（assets/appicon.ico，16~256 共 9 帧）里按当前 DPI
//     精确取帧 —— LoadImageW 指定 cx/cy 时由系统挑选最接近的帧，不会硬拉大；
//  2. SendMessageW(hwnd, WM_SETICON, ICON_BIG/ICON_SMALL, hIcon) 直接替换窗口图标，
//     Windows 任务栏、Alt+Tab、标题栏随即使用这张高清图；
//  3. Chromium 在窗口激活 / 任务栏刷新时可能重新覆盖图标，所以配一个低频守护：
//     每 4 秒比对窗口当前 HICON 是否仍是我们设的句柄，被覆盖就重设一次
//     （一次 EnumWindows + GetClassLongPtr，微秒级开销）。
package pcsgui

import (
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	wmGetIcon = 0x007F // WM_GETICON：读取窗口自身的大/小图标句柄
	wmSetIcon = 0x0080 // WM_SETICON：设置窗口大/小图标
	iconSmall = 0      // ICON_SMALL：标题栏左侧小图标
	iconBig   = 1      // ICON_BIG：任务栏 / Alt+Tab 大图标

	// GetSystemMetrics 索引：系统大/小图标边长（值已含 DPI 缩放）
	smCXIcon   = 11
	smCYIcon   = 12
	smCXSmIcon = 49
	smCYSmIcon = 50

	// GetClassLongPtrW 索引
	gclpHIcon   = ^uintptr(13) // -14，窗口类大图标
	gclpHIconSm = ^uintptr(33) // -34，窗口类小图标
)

var (
	taskbarUser32 = windows.NewLazySystemDLL("user32.dll")
	gdi32Mod      = windows.NewLazySystemDLL("gdi32.dll")

	procSendMessageIcon = taskbarUser32.NewProc("SendMessageW")
	procGetSysMetrics   = taskbarUser32.NewProc("GetSystemMetrics")
	procGetClassLongPtr = taskbarUser32.NewProc("GetClassLongPtrW")

	// 图标句柄只创建一次、进程存活期间不释放：WM_SETICON 把句柄交给了另一个进程，
	// 提前 DestroyIcon 会让窗口图标变空。
	taskbarIconOnce sync.Once
	taskbarBigIcon  uintptr
	taskbarSmIcon   uintptr
	taskbarIconPath string
)

// appIconPath 把内嵌的多分辨率品牌图标写到临时文件，返回路径（LoadImageW 只认文件/资源）。
func appIconPath() string {
	data, err := assetsFS.ReadFile("assets/appicon.ico")
	if err != nil {
		return ""
	}
	p := filepath.Join(os.TempDir(), "BaiduPCS-X2-app.ico")
	if err := os.WriteFile(p, data, 0o600); err != nil {
		return ""
	}
	return p
}

// ensureTaskbarIcons 按系统大/小图标度量加载图标句柄（每进程只做一次）。
func ensureTaskbarIcons() {
	taskbarIconOnce.Do(func() {
		taskbarIconPath = appIconPath()
		if taskbarIconPath == "" {
			logWarn("任务栏图标：内嵌 appicon.ico 读取失败，跳过原生图标注入")
			return
		}
		cx, _, _ := procGetSysMetrics.Call(smCXIcon)
		cy, _, _ := procGetSysMetrics.Call(smCYIcon)
		if cx == 0 || cy == 0 {
			cx, cy = 32, 32
		}
		hInst, _, _ := procTrayModuleHandle.Call(0)
		pathPtr, err := windows.UTF16PtrFromString(taskbarIconPath)
		if err != nil {
			return
		}
		big, _, _ := procTrayLoadImage.Call(
			hInst, uintptr(unsafe.Pointer(pathPtr)), imageIcon, cx, cy, lrLoadFromFile,
		)
		smCx, _, _ := procGetSysMetrics.Call(smCXSmIcon)
		smCy, _, _ := procGetSysMetrics.Call(smCYSmIcon)
		if smCx == 0 || smCy == 0 {
			smCx, smCy = 16, 16
		}
		small, _, _ := procTrayLoadImage.Call(
			hInst, uintptr(unsafe.Pointer(pathPtr)), imageIcon, smCx, smCy, lrLoadFromFile,
		)
		taskbarBigIcon, taskbarSmIcon = big, small
		logInfoKV("任务栏图标已按系统度量加载", map[string]any{
			"big": big, "small": small, "big_px": cx, "small_px": smCx,
		})
	})
}

// setWindowIcon 给指定窗口设置大/小图标；返回是否至少设置成功一项。
func setWindowIcon(hwnd uintptr) bool {
	if hwnd == 0 {
		return false
	}
	ok := false
	if taskbarBigIcon != 0 {
		procSendMessageIcon.Call(hwnd, wmSetIcon, iconBig, taskbarBigIcon)
		ok = true
	}
	if taskbarSmIcon != 0 {
		procSendMessageIcon.Call(hwnd, wmSetIcon, iconSmall, taskbarSmIcon)
		ok = true
	}
	return ok
}

// appWindows 枚举标题以 BaiduPCS-X2 开头的可见顶层窗口（即本程序的 --app 主窗口）。
// 纯 Win32 枚举，不经过 PowerShell，可在守护循环里低频调用。
func appWindows() []uintptr {
	var out []uintptr
	cb := syscall.NewCallback(func(hwnd uintptr, _ uintptr) uintptr {
		vis, _, _ := procEnumIsVisible.Call(hwnd)
		if vis == 0 {
			return 1 // 继续枚举
		}
		if t := windowTitle(hwnd); len(t) > 0 && len(t) >= 12 && t[:12] == "BaiduPCS-X2" {
			out = append(out, hwnd)
		}
		return 1
	})
	procEnumWindows.Call(cb, 0)
	return out
}

// windowIconHandle 读窗口当前的大图标句柄，用于判断是否被 Chromium 覆盖。
//
// 必须先用 WM_GETICON 取「窗口自己的图标」——WM_SETICON 设的正是它；
// GetClassLongPtr(GCLP_HICON) 读的是「窗口类」的图标，两者不是一回事，
// 只用后者会永远判为"被覆盖"，导致每轮都重复设置。
func windowIconHandle(hwnd uintptr) uintptr {
	if h, _, _ := procSendMessageIcon.Call(hwnd, wmGetIcon, iconBig, 0); h != 0 {
		return h
	}
	h, _, _ := procGetClassLongPtr.Call(hwnd, gclpHIcon)
	return h
}

// startTaskbarIconGuard 常驻守护：把高清图标注入 --app 窗口，并在被覆盖后重设。
//
// 为什么不只在开窗那一刻设一次：Chromium 会在页面加载完成、窗口激活、任务栏
// 缩略图刷新等时机重新写回自己的 favicon 图标。守护循环每 4 秒比对一次，
// 只有真的被换掉才重设，正常情况下零额外操作。
func startTaskbarIconGuard(stopCh <-chan struct{}) {
	ensureTaskbarIcons()
	if taskbarBigIcon == 0 {
		return
	}
	fixed := map[uintptr]bool{}
	scan := func() {
		for _, hwnd := range appWindows() {
			if windowIconHandle(hwnd) == taskbarBigIcon {
				continue
			}
			if setWindowIcon(hwnd) && !fixed[hwnd] {
				fixed[hwnd] = true
				logInfoKV("已注入任务栏高清图标", map[string]any{"hwnd": hwnd})
			}
		}
	}

	// 先扫一轮（窗口可能已经开好），再进守护循环兜住 Chromium 的后续覆盖
	scan()
	go func() {
		tick := time.NewTicker(3 * time.Second)
		defer tick.Stop()
		for {
			select {
			case <-stopCh:
				return
			case <-tick.C:
			}
			scan()
		}
	}()
}
