//go:build windows

// 系统托盘常驻实现（纯 Win32，不引入第三方 GUI 库、不依赖 CGO）。
//
// 二次开发导读：
//
//  1. 线程模型：Windows 窗口必须在「创建它的那个线程」上收发消息，因此托盘在
//     一条 goroutine 内完成 建窗口 → 注册通知区图标 → 跑消息循环，并用
//     runtime.LockOSThread 把这条 goroutine 钉在同一个 OS 线程上，避免 Go 运行时
//     把窗口和消息循环拆到不同线程导致收不到回调。
//  2. 用到的 Win32 API：RegisterClassExW 注册窗口类、CreateWindowExW 建一个
//     消息-only 隐藏窗口（HWND_MESSAGE，不显示在任务栏）、Shell_NotifyIconW
//     向通知区（托盘）增删图标；菜单用 CreatePopupMenu / AppendMenuW /
//     TrackPopupMenu。所有 DLL 过程在文件顶部惰性加载。
//  3. 回调链路：鼠标点托盘图标 → Shell_NotifyIcon 把 WM_APP+1 消息投到隐藏窗口
//     过程 trayWndProc；菜单项选择则走 WM_COMMAND。两类回调都在这里转成 Go 闭包
//     （TrayHandlers），上层 pcsgui.go 负责把它们接到「唤起窗口 / 退出」等动作。
//  4. 新增菜单项：在 idTray* 常量里加一个 ID，showTrayMenu 里 AppendMenu，
//     trayWndProc 的 WM_COMMAND 分支里接对应闭包即可。
package pcsgui

import (
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Win32 错误码（仅列举托盘链路会判别的几项）
const (
	errClassAlreadyExists = 1410 // ERROR_CLASS_ALREADY_EXISTS：窗口类已注册，不算失败
)

// ---- Win32 常量（与 windows.h 对齐，值不要改）----
const (
	// Shell_NotifyIconW 动作
	nidAdd    = 0x00000000 // NIM_ADD：新增托盘图标
	nidDelete = 0x00000002 // NIM_DELETE：移除托盘图标
	nidSetVer = 0x00000004 // NIM_SETVERSION：通知图标版本

	// NOTIFYICONDATA.uFlags 位
	nifIcon = 0x00000002 // NIF_ICON：使用 hIcon
	nifMsg  = 0x00000001 // NIF_MESSAGE：鼠标消息回投窗口
	nifTip  = 0x00000004 // NIF_TIP：使用 szTip 悬浮提示

	// 窗口消息
	wmLbUp    = 0x0202 // WM_LBUTTONUP：左键抬起
	wmRbUp    = 0x0205 // WM_RBUTTONUP：右键抬起
	wmCommand = 0x0111 // WM_COMMAND：菜单/控件命令
	wmDestroy = 0x0002 // WM_DESTROY
	wmQuit    = 0x0012 // WM_QUIT：投递到隐藏窗口后消息循环退出
	wmTray    = 0x8001 // WM_APP+1：自定义的托盘图标回调消息
	wmClip    = 0x031D // WM_CLIPBOARDUPDATE：剪贴板内容变化（AddClipboardFormatListener 注册后投递）

	// LoadImageW 图标类型与加载标志
	imageIcon      = 1    // IMAGE_ICON：加载图标
	lrLoadFromFile = 0x10 // LR_LOADFROMFILE：从文件加载图标
	lrDefaultSize  = 0x40 // LR_DEFAULTSIZE：按系统默认尺寸兜底

	// GetDeviceCaps 索引：LOGPIXELSY = 90，取屏幕纵向每英寸像素数（即 DPI）
	logPixelsY = 90

	// 菜单样式
	mfString    = 0x00000000 // MF_STRING：普通文本菜单项
	mfSeparator = 0x00000800 // MF_SEPARATOR：菜单分隔线
	tpmRight    = 0x00000008 // TPM_RIGHTALIGN：菜单按光标右对齐

	// 托盘菜单命令 ID（自定义，不与系统冲突即可）
	idTrayShow      = 1001
	idTraySettings  = 1002
	idTrayQuit      = 1003
	idTrayCancelAll = 1004
	idTrayRetryAll  = 1005

	notifyIconVersion = 3     // NOTIFYICON_VERSION（Win7 及以上兼容）
	idiApplication    = 32512 // IDI_APPLICATION：系统默认应用图标
	idcArrow          = 32514 // IDC_ARROW：系统默认箭头光标（窗口类必备，避免空光标句柄）
	// hwndMessage = HWND_MESSAGE：消息-only 窗口的父句柄，WinUser.h 定义为 (HWND)-3。
	// 注意不要写成 -1：-1 是 HWND_TOPMOST（置顶层级常量），拿它当父窗口会被判无效句柄，
	// CreateWindowExW 返回 NULL 并报 ERROR_INVALID_WINDOW_HANDLE(1400)。
	// Go 不允许负常量直接转 uintptr，这里用按位取反：^2 = 0xFF…FFFD，即 -3 的位模式。
	hwndMessage  = ^uintptr(2)
	wsOverlapped = 0x00000000 // WS_OVERLAPPED：普通顶层窗口（兜底创建时不置 WS_VISIBLE，保持隐藏）
)

var (
	trayUser32 = syscall.NewLazyDLL("user32.dll")
	trayShell  = syscall.NewLazyDLL("shell32.dll")
	gdi32      = syscall.NewLazyDLL("gdi32.dll") // 取系统 DPI 用（GetDeviceCaps）

	procTrayRegisterClass  = trayUser32.NewProc("RegisterClassExW")
	procTrayCreateWindow   = trayUser32.NewProc("CreateWindowExW")
	procTrayDefProc        = trayUser32.NewProc("DefWindowProcW")
	procTrayGetMessage     = trayUser32.NewProc("GetMessageW")
	procTrayTranslate      = trayUser32.NewProc("TranslateMessage")
	procTrayDispatch       = trayUser32.NewProc("DispatchMessageW")
	procTrayPopupMenu      = trayUser32.NewProc("CreatePopupMenu")
	procTrayAppendMenu     = trayUser32.NewProc("AppendMenuW")
	procTrayTrackMenu      = trayUser32.NewProc("TrackPopupMenu")
	procTrayDestroyMenu    = trayUser32.NewProc("DestroyMenu")
	procTraySetForeground  = trayUser32.NewProc("SetForegroundWindow")
	procTrayGetCursorPos   = trayUser32.NewProc("GetCursorPos")
	procTrayLoadIcon       = trayUser32.NewProc("LoadIconW")
	procTrayLoadImage      = trayUser32.NewProc("LoadImageW")
	procTrayPostMessage    = trayUser32.NewProc("PostMessageW")
	procTrayLoadCursor     = trayUser32.NewProc("LoadCursorW")
	procTrayShellNotify    = trayShell.NewProc("Shell_NotifyIconW")
	procTrayModuleHandle   = kernel32.NewProc("GetModuleHandleW")
	procGetCurrentThreadId = kernel32.NewProc("GetCurrentThreadId")
	procAddClipListener    = trayUser32.NewProc("AddClipboardFormatListener")
	procRemoveClipListener = trayUser32.NewProc("RemoveClipboardFormatListener")
	// 托盘图标按 DPI 选帧用：GetDC/GetDeviceCaps/ReleaseDC 取系统 DPI（LOGPIXELSY）
	procTrayGetDC          = trayUser32.NewProc("GetDC")
	procTrayReleaseDC      = trayUser32.NewProc("ReleaseDC")
	procTrayGetDeviceCaps  = gdi32.NewProc("GetDeviceCaps")
)

// ---- Win32 结构体（内存布局必须与 C 版一致，字段顺序/类型不要随意调整）----

// wndClassExW 对应 WNDCLASSEXW：窗口类注册信息。
type wndClassExW struct {
	cbSize        uint32
	style         uint32
	lpfnWndProc   uintptr
	cbClsExtra    int32
	cbWndExtra    int32
	hInstance     uintptr
	hIcon         uintptr
	hCursor       uintptr
	hbrBackground uintptr
	lpszMenuName  *uint16
	lpszClassName *uint16
	hIconSm       uintptr
}

// msgW 对应 MSG：一条 Windows 消息。
type msgW struct {
	hwnd    uintptr
	message uint32
	wParam  uintptr
	lParam  uintptr
	time    uint32
	ptX     int32
	ptY     int32
}

// pointW 对应 POINT：屏幕/客户区坐标（GetCursorPos 取屏幕坐标）。
type pointW struct {
	x int32
	y int32
}

// guidW 对应 Windows GUID（16 字节），NOTIFYICONDATAW.guidItem 字段用；
// 布局必须与 C 版一致：Data1(4) Data2(2) Data3(2) Data4[8]。
type guidW struct {
	data1 uint32
	data2 uint16
	data3 uint16
	data4 [8]byte
}

// notifyIconDataW 对应 NOTIFYICONDATAW（Unicode 版）。
// 注意：dwInfoFlags 之后必须紧跟 16 字节 guidItem，再放 hBalloonIcon，
// 少一个字段会导致 cbSize 错位、Shell_NotifyIcon 读取越界。
type notifyIconDataW struct {
	cbSize       uint32
	hWnd         uintptr
	uID          uint32
	uFlags       uint32
	uCallbackMsg uint32
	hIcon        uintptr
	szTip        [128]uint16
	dwState      uint32
	dwStateMask  uint32
	szInfo       [256]uint16
	uVersion     uint32
	szInfoTitle  [64]uint16
	dwInfoFlags  uint32
	guidItem     guidW
	hBalloonIcon uintptr
}

// 托盘全局状态（只在托盘专属线程内读写；回调经 Go 闭包回到上层）。
var (
	trayHandlers TrayHandlers
	trayProcRef  uintptr // 持有 NewCallback 返回值，防止被 GC 回收
	trayHwnd     uintptr
	trayOK       bool // 图标是否注册成功
	// onClipboardChange 剪贴板变化回调，由 pcsgui.go 绑定到 SSE 总线；
	// 非 Windows 平台在 platform_other.go 提供同名空桩。
	onClipboardChange func()
)

// trayWndProc 是托盘隐藏窗口的窗口过程：接收托盘鼠标消息与菜单命令。
func trayWndProc(hwnd uintptr, msg uint32, wParam, lParam uintptr) uintptr {
	switch msg {
	case wmTray: // 托盘图标上的鼠标动作
		switch lParam & 0xFFFF {
		case wmLbUp: // 左键：唤起主窗口
			traySafe(trayHandlers.OnShow)
		case wmRbUp: // 右键：弹出上下文菜单
			showTrayMenu(hwnd, lParam)
		}
	case wmCommand: // 菜单项命令
		switch wParam & 0xFFFF {
		case idTrayShow:
			traySafe(trayHandlers.OnShow)
		case idTraySettings:
			traySafe(trayHandlers.OnSettings)
		case idTrayCancelAll:
			traySafe(trayHandlers.OnCancelAll)
		case idTrayRetryAll:
			traySafe(trayHandlers.OnRetryAll)
		case idTrayQuit:
			trayRemoveIcon()
			traySafe(trayHandlers.OnQuit)
		}
	case wmClip: // 剪贴板内容变化：经回调扇出给前端读取
		traySafe(onClipboardChange)
	case wmDestroy:
		// 退出窗口前注销剪贴板监听，避免残留通知投递到已销毁窗口。
		procRemoveClipListener.Call(hwnd)
		return 0
	}
	ret, _, _ := procTrayDefProc.Call(hwnd, uintptr(msg), wParam, lParam)
	return ret
}

// errnoOf 从 syscall 返回的 error 中取出 Win32 数值错误码；取不到返回 0。
// 注意：Go syscall 的第三返回值可能携带陈旧的 GetLastError，优先用它本身的 Errno。
func errnoOf(err error) uint32 {
	if e, ok := err.(syscall.Errno); ok {
		return uint32(e)
	}
	return 0
}

// traySafe 在回调线程里执行上层闭包，recover 兜底，避免 panic 击穿消息循环。
func traySafe(fn func()) {
	defer func() { _ = recover() }()
	if fn != nil {
		fn()
	}
}

// showTrayMenu 右键弹出托盘上下文菜单。
// 注意：托盘回调消息的 lParam 低位只是鼠标消息码（WM_RBUTTONUP 等），并不打包坐标；
// 菜单必须定位到光标处，因此用 GetCursorPos 取屏幕坐标再交给 TrackPopupMenu。
func showTrayMenu(hwnd uintptr, _ uintptr) {
	var pt pointW
	procTrayGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))

	hMenu, _, _ := procTrayPopupMenu.Call()
	if hMenu == 0 {
		logErr("托盘菜单创建失败: %v", windows.GetLastError())
		return
	}
	defer procTrayDestroyMenu.Call(hMenu)

	trayAppendItem(hMenu, idTrayShow, "显示主窗口")
	trayAppendItem(hMenu, idTraySettings, "设置")
	trayAppendSeparator(hMenu)
	trayAppendItem(hMenu, idTrayCancelAll, "批量取消任务")
	trayAppendItem(hMenu, idTrayRetryAll, "重试全部失败")
	trayAppendSeparator(hMenu)
	trayAppendItem(hMenu, idTrayQuit, "退出程序")

	// TrackPopupMenu 要求先把前台窗口切到本线程，否则菜单点击后不自动收起。
	procTraySetForeground.Call(hwnd)
	procTrayTrackMenu.Call(hMenu, tpmRight, uintptr(pt.x), uintptr(pt.y), 0, hwnd, 0)
}

// trayAppendItem 向菜单追加一条文本项。
func trayAppendItem(hMenu uintptr, id uintptr, label string) {
	p, _ := windows.UTF16PtrFromString(label)
	procTrayAppendMenu.Call(hMenu, mfString, id, uintptr(unsafe.Pointer(p)))
}

// trayAppendSeparator 向菜单追加一条分隔线。
func trayAppendSeparator(hMenu uintptr) {
	procTrayAppendMenu.Call(hMenu, mfSeparator, 0, 0)
}

// trayRemoveIcon 从通知区移除托盘图标（退出前调用，避免图标残留）。
func trayRemoveIcon() {
	if trayHwnd == 0 {
		return
	}
	nid := notifyIconDataW{
		cbSize: uint32(unsafe.Sizeof(notifyIconDataW{})),
		hWnd:   trayHwnd,
		uID:    1,
	}
	procTrayShellNotify.Call(nidDelete, uintptr(unsafe.Pointer(&nid)))
}

// loadTrayIcon 从内嵌 assets/tray.ico 写临时文件后按系统 DPI 加载托盘图标。
// 内嵌 ico 与 exe 同包，不依赖外部文件；加载失败返回 0，由上层退回系统默认图标。
//
// 为什么不再固定 16x16：Windows 在 125% / 150% / 200% 缩放下，通知区图标实际占
// 20 / 24 / 32 像素。固定请求 16x16 会被系统二次拉伸，边缘发虚 —— 这是托盘图标
// 「模糊」的直接原因。这里按 DPI 请求最接近的原生尺寸，由 ico 内对应帧直出。
func loadTrayIcon() uintptr {
	data, err := assetsFS.ReadFile("assets/tray.ico")
	if err != nil {
		logWarn("内嵌托盘图标读取失败: %v", err)
		return 0
	}
	tmp := filepath.Join(os.TempDir(), "BaiduPCS-X2-tray.ico")
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		logWarn("托盘图标临时文件写入失败: %v", err)
		return 0
	}
	pathPtr, err := windows.UTF16PtrFromString(tmp)
	if err != nil {
		return 0
	}
	dpi := systemDPI()
	px := trayIconSizeForDPI(dpi)
	logInfoKV("托盘图标按 DPI 选帧", map[string]any{"dpi": dpi, "px": px})
	hInst, _, _ := procTrayModuleHandle.Call(0)
	hIcon, _, _ := procTrayLoadImage.Call(
		hInst,
		uintptr(unsafe.Pointer(pathPtr)),
		imageIcon,
		px, px,
		lrLoadFromFile|lrDefaultSize,
	)
	return hIcon
}

// trayIconSizeForDPI 把系统 DPI 映射为通知区图标应取的原生像素边长。
// 依据：Windows 通知区基准 16px，125%→20、150%→24、200%→32、250%+→48。
func trayIconSizeForDPI(dpi uint32) uintptr {
	switch {
	case dpi >= 240:
		return 48
	case dpi >= 192:
		return 32
	case dpi >= 144:
		return 24
	case dpi >= 120:
		return 20
	default:
		return 16
	}
}

// systemDPI 读取系统 DPI（LOGPIXELSY）；取不到按 96 处理，绝不让图标直接缺失。
func systemDPI() uint32 {
	hdc, _, _ := procTrayGetDC.Call(0)
	if hdc == 0 {
		return 96
	}
	defer procTrayReleaseDC.Call(0, hdc)
	v, _, _ := procTrayGetDeviceCaps.Call(hdc, logPixelsY)
	if v == 0 {
		return 96
	}
	return uint32(v)
}

// StopTray 退出前通知托盘线程退出：先移除通知区图标，再向隐藏窗口投递 WM_QUIT，
// 让消息循环 break、托盘 goroutine 收尾返回。必须在 shutdown 中调用，否则托盘线程
// 阻塞在 GetMessage，进程无法退出、exe 文件被占用。
func StopTray() {
	if trayHwnd == 0 {
		return
	}
	trayRemoveIcon()
	procTrayPostMessage.Call(trayHwnd, wmQuit, 0, 0)
}

// StartTray 启动托盘：内部起专属线程建窗口、注册图标并跑消息循环。
// 返回 true 表示图标注册成功；false 表示托盘不可用（上层按非常驻模式处理）。
// 只应调用一次。
func StartTray(h TrayHandlers) bool {
	trayHandlers = h
	ready := make(chan struct{})
	// ready 只关闭一次：注册成功后在进入消息循环前显式通知；失败路径由 defer 兜底通知。
	// 注意：消息循环是无限阻塞的，若把 close(ready) 放到 defer，goroutine 永不返回，
	// 主流程会永久卡在 <-ready，导致主窗口不弹出。
	var once sync.Once
	signalReady := func() { once.Do(func() { close(ready) }) }

	go func() {
		// 窗口与消息循环必须留在同一 OS 线程。
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		// 无论中途哪一步失败或 panic，都保证 ready 被关闭，避免上层永久阻塞。
		defer signalReady()
		// panic 兜底：托盘线程崩溃不能击穿进程，原因落日志便于定位。
		defer func() {
			if r := recover(); r != nil {
				logErr("托盘线程 panic: %v", r)
			}
		}()

		className, err := windows.UTF16PtrFromString("BaiduPCSX2TrayWnd")
		if err != nil {
			logErr("托盘类名编码失败: %v", err)
			return
		}
		trayProcRef = syscall.NewCallback(trayWndProc)

		hInst, _, _ := procTrayModuleHandle.Call(0) // NULL = 当前进程模块句柄
		tid, _, _ := procGetCurrentThreadId.Call()
		logInfoKV("托盘线程启动", map[string]any{"pid": syscall.Getpid(), "tid": tid, "hInst": hInst})

		// 加载默认箭头光标：部分系统窗口类要求 hCursor 非空，空光标句柄可能导致建窗异常。
		hCursor, _, _ := procTrayLoadCursor.Call(0, idcArrow)

		wc := wndClassExW{
			cbSize:        uint32(unsafe.Sizeof(wndClassExW{})),
			lpfnWndProc:   trayProcRef,
			hInstance:     hInst,
			hCursor:       hCursor,
			lpszClassName: className,
		}
		atom, _, regErr := procTrayRegisterClass.Call(uintptr(unsafe.Pointer(&wc)))
		if atom == 0 {
			// 类已存在（1410）在重复进入时不算失败；其余错误码才中断。
			if e := windows.GetLastError(); e != syscall.Errno(errClassAlreadyExists) {
				logErrKV("托盘窗口类注册失败", map[string]any{
					"err": regErr, "win32": errnoOf(regErr), "hInst": hInst,
					"sizeofWC": unsafe.Sizeof(wndClassExW{}),
				})
				return
			}
			logWarn("托盘窗口类已存在，复用既有类")
		}

		// createHiddenWindow 按指定父窗口/样式建隐藏窗口；返回窗口句柄与 Win32 错误码。
		createHiddenWindow := func(parent uintptr, style uint32) (uintptr, uint32) {
			hw, _, cErr := procTrayCreateWindow.Call(
				0,                                  // dwExStyle
				uintptr(unsafe.Pointer(className)), // lpClassName
				0,                                  // lpWindowName
				uintptr(style),                     // dwStyle
				0, 0, 0, 0,
				parent, 0, hInst, 0,
			)
			return hw, errnoOf(cErr)
		}

		// 主路径：消息-only 窗口（HWND_MESSAGE，不出现在任务栏）。
		hwnd, code := createHiddenWindow(hwndMessage, 0)
		if hwnd == 0 {
			// 兜底路径：消息-only 窗口在个别系统/会话下建不出来，改试普通隐藏顶层窗口
			// （父句柄为 0，样式不含 WS_VISIBLE，仍保持不可见）。
			logWarnKV("消息-only 窗口创建失败，改试隐藏顶层窗口", map[string]any{
				"win32": code, "hInst": hInst, "parent": hwndMessage,
			})
			hwnd, code = createHiddenWindow(0, wsOverlapped)
		}
		if hwnd == 0 {
			logErrKV("托盘隐藏窗口创建失败（两种方式均失败）", map[string]any{
				"win32": code, "hInst": hInst, "tid": tid,
			})
			return
		}
		trayHwnd = hwnd
		logInfoKV("托盘隐藏窗口已创建", map[string]any{"hwnd": hwnd})

		// 注册剪贴板格式监听：之后剪贴板内容变化会收到 WM_CLIPBOARDUPDATE。
		// 失败不致命，前端仍保留轮询兜底。
		if ok, _, _ := procAddClipListener.Call(hwnd); ok == 0 {
			logWarn("剪贴板监听注册失败(AddClipboardFormatListener): win32=%d", windows.GetLastError())
		}

		// 优先从内嵌 assets/tray.ico 加载品牌小图标；取不到再退回系统默认应用图标。
		hIcon := loadTrayIcon()
		var flags uint32 = nifMsg | nifTip
		if hIcon != 0 {
			flags |= nifIcon
		} else {
			hIcon, _, _ = procTrayLoadIcon.Call(0, idiApplication)
			if hIcon != 0 {
				flags |= nifIcon
			} else {
				logWarn("托盘默认图标加载失败: win32=%d", windows.GetLastError())
			}
		}
		logInfoKV("托盘图标句柄", map[string]any{"hIcon": hIcon, "flags": flags})

		nid := notifyIconDataW{
			cbSize:       uint32(unsafe.Sizeof(notifyIconDataW{})),
			hWnd:         trayHwnd,
			uID:          1,
			uFlags:       flags,
			uCallbackMsg: wmTray,
			hIcon:        hIcon,
		}
		for i, c := range windows.StringToUTF16("BaiduPCS-X2") {
			if i >= len(nid.szTip) {
				break
			}
			nid.szTip[i] = c
		}

		// NIM_ADD：首次通知区偶尔尚未就绪，失败时隔 150ms 重试一次。
		addNotify := func() (uintptr, uintptr, error) {
			return procTrayShellNotify.Call(nidAdd, uintptr(unsafe.Pointer(&nid)))
		}
		ok, lastErr, _ := addNotify()
		if ok == 0 {
			logWarn("托盘图标首次注册失败(Shell_NotifyIcon NIM_ADD)，重试一次: win32=%d", windows.GetLastError())
			time.Sleep(150 * time.Millisecond)
			ok, lastErr, _ = addNotify()
		}
		if ok == 0 {
			logErr("托盘图标注册失败(Shell_NotifyIcon): win32=%d", lastErr)
			return
		}
		// 声明通知图标版本，保证消息/菜单行为按新协议解析。
		nid.uVersion = notifyIconVersion
		procTrayShellNotify.Call(nidSetVer, uintptr(unsafe.Pointer(&nid)))

		trayOK = true
		logInfo("系统托盘已启动")
		// 图标已注册成功：先通知主流程继续（主流程随后才会拉起主窗口），
		// 再进入阻塞消息循环；signalReady 用 Once 保证不重复关闭通道。
		signalReady()

		// 消息循环：收到 WM_QUIT 才退出；其余消息派发给窗口过程。
		var m msgW
		for {
			r, _, _ := procTrayGetMessage.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
			if r == 0 { // WM_QUIT
				break
			}
			procTrayTranslate.Call(uintptr(unsafe.Pointer(&m)))
			procTrayDispatch.Call(uintptr(unsafe.Pointer(&m)))
		}
	}()

	<-ready
	return trayOK
}
