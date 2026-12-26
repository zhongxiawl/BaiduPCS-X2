//go:build windows

package desktop

// 本文件是 Windows 侧的原生外壳：自己建窗口（HWND），把 WebView2 控件挂上去渲染界面。
//
// 与旧版（pcsgui 借 Edge/Chrome 的 --app 窗口）的本质区别：
//   - 窗口由本进程创建：窗口类、图标、DPI、最小尺寸、任务栏按钮归属全部自己做，
//     不会再出现「任务栏图标取网页 favicon 被缩放糊掉」这种借壳副作用。
//   - 不启动任何外部浏览器进程，不读用户浏览器的配置、扩展、书签。
//   - 前后端同进程走消息桥（见 bridge.go），没有本地端口、没有令牌、没有超时兜底。
//
// 依赖：WebView2 运行时（Win11 自带；Win10 装过新版 Edge 即有）。
// 运行所需的 WebView2Loader.dll 已内嵌，首次启动释放到配置目录并预加载，
// 保持「单个 exe 解压即用」。

import (
	_ "embed"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"github.com/zzl/go-com/com"
	"github.com/zzl/go-webview2/wv2"
	"github.com/zzl/go-win32api/v2/win32"
)

// 前端是单文件（样式与脚本已内联）：用 NavigateToString 直接灌进控件，
// 不需要把资源铺到磁盘，也不需要虚拟主机映射，启动更快、失败点更少。
//
//go:embed ui/index.html
var indexHTML string

// 品牌图标（云+下载箭头+闪电，多尺寸 16→256 的 ico）。随 exe 内嵌，
// 启动时落临时文件再按尺寸取帧，不依赖 exe 资源段里不固定的资源 ID。
//
//go:embed assets/BaiduPCS-Go.ico
var iconICO []byte

const (
	windowClass = "BaiduPCS-X2-Desktop"
	// 自定义消息：后台 goroutine 要往 UI 线程投递动作时用（WebView2 接口不是线程安全的）
	wmAppInvoke = win32.WM_APP + 1
)

// 运行期全局。桌面版只有一个主窗口，用包级变量比到处传结构体更直白。
var (
	gHwnd  win32.HWND
	gCtrl  *wv2.ICoreWebView2Controller
	gWeb   *wv2.ICoreWebView2
	gMu    sync.Mutex
	gQueue []func()
	// gScope 是整个进程存活期持有的 COM scope。controller/web 这类由
	// WebView2 回调交付的外部 COM 指针必须登记进它并 AddRef 持有，
	// 否则回调返回后引用计数回落、对象被释放，Go 侧留下野指针，
	// 下次 WM_SIZE 再调 SetBounds 就是 SIGSEGV（0xc0000005），recover 接不住。
	gScope *com.Scope
)

// Run 创建窗口、初始化 WebView2 并进入消息循环，直到窗口关闭。
func Run(opts Options) error {
	initDesktopLogger(filepath.Join(opts.ConfigDir, "desktop.log"))
	logInfo("桌面版启动：版本 %s 架构 %s", opts.Version, runtime.GOARCH)

	// 1) 双保险准备加载器：先落盘，再按绝对路径预加载。
	//    wv2 包内部是 syscall.NewLazyDLL("WebView2Loader.dll") 按模块名加载，
	//    Windows 对已加载的同名模块直接复用，所以这里加载成功后，
	//    后续所有 WebView2 调用都不会再去找路径、也不再依赖工作目录。
	if err := prepareLoader(opts.ConfigDir); err != nil {
		fatalBox("准备 WebView2 加载器失败", err)
		return err
	}

	// 2) 高 DPI 感知必须在建窗前设置，否则整窗被系统位图拉伸，界面发虚。
	if ok, e := win32.SetProcessDpiAwarenessContext(win32.DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2); ok == win32.FALSE {
		logWarn("设置 DPI 感知失败（继续，高分屏可能发虚）: %v", e)
	}

	// 3) 当前线程做 STA 初始化：WebView2 的所有回调都在这个线程的消息泵里触发。
	com.Initialize()
	defer com.Uninitialize()

	// 3b) 必须建一个 scope。go-com 的 AddToScope 在「没有当前 scope」时是直接
	//     log.Panic("no current scope")——而 wv2 的 NewXxxHandlerByFunc(fn, true)
	//     第二个参数正是 scoped=true，会立刻往 scope 里登记。
	//     缺这一步的表现就是：窗口都建好了，刚进 WebView2 初始化进程就没了，
	//     一句提示都没有。（v5.0.0 闪退的真实原因）
	//     scope 是 goroutine-local 的，而消息循环与全部 COM 回调都在主 goroutine，
	//     所以一个全局 scope 就够；进程退出时统一 Leave 释放。
	scope := com.NewScope()
	gScope = scope
	defer scope.Leave()

	// 4) 建窗
	if err := createWindow(opts.Version); err != nil {
		fatalBox("创建窗口失败", err)
		return err
	}

	// 5) 初始化 WebView2（异步链，完成后自动显示窗口）
	if err := startWebView(opts); err != nil {
		fatalBox("初始化 WebView2 失败", err)
		return err
	}

	// 退出前把任务历史落盘一次：仍在 running 的任务下次启动会被标记为中断。
	defer taskMgr.Persist()

	// 6) 消息循环
	msgLoop()
	return nil
}

// prepareLoader 释放并预加载 WebView2Loader.dll。
//
// 落点优先 exe 同目录：Windows 加载 DLL 时第一站就是 exe 所在目录，
// 放这里最不容易出意外（用户把 exe 单独拷走也能跑）。
// 目录只读（装在 Program Files、或被杀软锁住）时退回配置目录，
// 再用绝对路径预加载一次——Windows 对已加载的同名模块直接复用，
// 之后 Go 侧按名字加载必然命中。
func prepareLoader(cfgDir string) error {
	blob := loaderBlob
	candidates := make([]string, 0, 2)
	// 用户自己往 exe 目录放了一份（绿色版常见做法）就尊重它，不再另写一份
	if exe, err := os.Executable(); err == nil {
		p := filepath.Join(filepath.Dir(exe), "WebView2Loader.dll")
		if _, err := os.Stat(p); err == nil {
			candidates = append(candidates, p)
		}
	}
	// 默认落点：配置目录。不放 exe 目录，避免在用户桌面/下载夹里凭空多出一个 DLL
	candidates = append(candidates, filepath.Join(cfgDir, "rt", "WebView2Loader.dll"))

	var lastErr error
	for _, dll := range candidates {
		if err := os.MkdirAll(filepath.Dir(dll), 0o755); err != nil {
			lastErr = err
			continue
		}
		if fi, err := os.Stat(dll); err != nil || fi.Size() != int64(len(blob)) {
			if err := os.WriteFile(dll, blob, 0o644); err != nil {
				lastErr = err
				continue
			}
			bootLog("已释放加载器 %s（%d 字节）", dll, len(blob))
		}
		p, err := syscall.UTF16PtrFromString(dll)
		if err != nil {
			lastErr = err
			continue
		}
		loadLib := syscall.NewLazyDLL("kernel32.dll").NewProc("LoadLibraryW")
		h, _, loadErr := loadLib.Call(uintptr(unsafe.Pointer(p)))
		if h == 0 {
			lastErr = fmt.Errorf("LoadLibrary(%s) 失败：%v", dll, loadErr)
			continue
		}
		bootLog("加载器已就绪：%s", dll)
		return nil
	}
	if lastErr == nil {
		lastErr = errors.New("找不到可写位置释放 WebView2Loader.dll")
	}
	return lastErr
}

// createWindow 注册窗口类并创建主窗口。
func createWindow(version string) error {
	hInst, _ := win32.GetModuleHandleW(nil)
	cursor, _ := win32.LoadCursorW(0, win32.IDC_ARROW)

	cls := win32.WNDCLASSEXW{
		CbSize:        uint32(unsafe.Sizeof(win32.WNDCLASSEXW{})),
		Style:         win32.CS_HREDRAW | win32.CS_VREDRAW,
		LpfnWndProc:   syscall.NewCallback(wndProc),
		HInstance:     hInst,
		HIcon:         loadIcon(hInst, 32),
		HIconSm:       loadIcon(hInst, 16),
		HCursor:       cursor,
		HbrBackground: win32.HBRUSH(win32.COLOR_WINDOW + 1),
		LpszClassName: win32.StrToPwstr(windowClass),
	}
	if atom, e := win32.RegisterClassExW(&cls); atom == 0 {
		return fmt.Errorf("RegisterClassEx 失败：%v", e)
	}

	// 初始尺寸按 96 DPI 的 1380×900 设计，再按屏幕 DPI 放大
	w, h := int32(1380), int32(900)
	if dpi := win32.GetDpiForSystem(); dpi > 96 {
		w = w * int32(dpi) / 96
		h = h * int32(dpi) / 96
	}
	style := win32.WINDOW_STYLE(win32.WS_OVERLAPPEDWINDOW)
	rc := win32.RECT{Right: w, Bottom: h}
	win32.AdjustWindowRect(&rc, style, win32.FALSE)
	cw, ch := rc.Right-rc.Left, rc.Bottom-rc.Top
	sw, _ := win32.GetSystemMetrics(win32.SM_CXSCREEN)
	sh, _ := win32.GetSystemMetrics(win32.SM_CYSCREEN)
	x, y := (sw-cw)/2, (sh-ch)/2
	if x < 0 {
		x = 32
	}
	if y < 0 {
		y = 32
	}

	hwnd, e := win32.CreateWindowExW(0,
		win32.StrToPwstr(windowClass),
		win32.StrToPwstr("BaiduPCS-X2  "+version),
		style, x, y, cw, ch, 0, 0, hInst, nil)
	if hwnd == 0 {
		return fmt.Errorf("CreateWindowEx 失败：%v", e)
	}
	gHwnd = hwnd
	logInfo("窗口已创建 hwnd=%v 客户区=%dx%d dpi=%d", hwnd, cw, ch, win32.GetDpiForSystem())
	// 先不显示，等界面加载完成再亮出来，避免白屏闪烁
	return nil
}

// loadIcon 按目标尺寸取品牌图标。按尺寸取帧而不是「取一张再缩放」，
// 这是任务栏/标题栏图标清晰的正确做法：让系统从多尺寸 ico 里挑合适的帧。
//
// 路线与旧版托盘一致：内嵌 ico 落临时文件，LoadImageW 带 LR_LOADFROMFILE
// 从文件取帧。不走 exe 资源段按 ID 取——goversioninfo 生成的 syso 资源 ID
// 不固定，取不到就会回落系统默认方块，标题栏/任务栏就成了灰块。
func loadIcon(hInst win32.HINSTANCE, size int32) win32.HICON {
	dir := filepath.Join(meta.ConfigDir, "rt")
	_ = os.MkdirAll(dir, 0o755)
	icoPath := filepath.Join(dir, "app.ico")
	// 图标字节固定，启动时覆盖写一次即可；写失败后面取文件会回落默认图标。
	_ = os.WriteFile(icoPath, iconICO, 0o644)
	p, err := syscall.UTF16PtrFromString(icoPath)
	if err != nil {
		return fallbackIcon()
	}
	h, _ := win32.LoadImageW(hInst, win32.PWSTR(unsafe.Pointer(p)), win32.IMAGE_ICON, size, size, win32.LR_LOADFROMFILE|win32.LR_DEFAULTCOLOR)
	if h != 0 {
		return win32.HICON(h)
	}
	return fallbackIcon()
}

// fallbackIcon 取不到品牌图标时退回系统默认应用图标，绝不让句柄为空导致窗口类注册失败。
func fallbackIcon() win32.HICON {
	ico, _ := win32.LoadIconW(0, win32.IDI_APPLICATION)
	return ico
}

// wndProc 窗口过程。全部消息都在 UI 线程，是唯一能安全操作 WebView2 的地方。
func wndProc(hwnd win32.HWND, msg uint32, wParam win32.WPARAM, lParam win32.LPARAM) win32.LRESULT {
	// 从 Windows 进到 Go 的回调里一旦 panic，没有任何上层能接住，进程会直接消失。
	// 这里兜住并落盘，至少留下是哪条消息出的问题。
	defer func() {
		if r := recover(); r != nil {
			bootLog("窗口过程 panic：msg=0x%x err=%v", msg, r)
		}
	}()
	switch msg {
	case win32.WM_SIZE:
		if gCtrl != nil {
			var rc win32.RECT
			win32.GetClientRect(hwnd, &rc)
			gCtrl.SetBounds(wv2.TagRECT{Left: 0, Top: 0, Right: rc.Right, Bottom: rc.Bottom})
		}
		return 0

	case win32.WM_GETMINMAXINFO:
		// 再小就装不下侧边栏 + 表格，直接给个下限
		mmi := (*win32.MINMAXINFO)(unsafe.Pointer(lParam))
		if mmi != nil {
			mmi.PtMinTrackSize.X = 900
			mmi.PtMinTrackSize.Y = 600
		}
		return 0

	case wmAppInvoke:
		runQueue()
		return 0

	case win32.WM_CLOSE:
		win32.DestroyWindow(hwnd)
		return 0

	case win32.WM_DESTROY:
		win32.PostQuitMessage(0)
		return 0
	}
	return win32.DefWindowProcW(hwnd, msg, wParam, lParam)
}

// postUI 把动作排进 UI 线程队列并唤醒消息泵。
func postUI(fn func()) {
	gMu.Lock()
	gQueue = append(gQueue, fn)
	gMu.Unlock()
	win32.PostMessageW(gHwnd, wmAppInvoke, 0, 0)
}

func runQueue() {
	gMu.Lock()
	q := gQueue
	gQueue = nil
	gMu.Unlock()
	for _, fn := range q {
		fn()
	}
}

// startWebView 初始化 WebView2。环境创建是异步的，所以这里用回调链：
// 环境就绪 → 建控制器 → 配置设置 → 注册消息与导航回调 → 灌入前端 → 显示窗口。
func startWebView(opts Options) (err error) {
	// 三方 COM 绑定里有若干处是 log.Panic 而不是返回错误（例如缺 scope）。
	// 这里统一兜成 error，交给上层弹窗，用户至少能看到原因。
	defer func() {
		if r := recover(); r != nil {
			bootLog("初始化 WebView2 时 panic：%v", r)
			err = fmt.Errorf("初始化 WebView2 时崩溃：%v", r)
		}
	}()

	// 没装运行时就别往下走，给一句人能看懂的话
	if v := WebView2Version(); v == "" {
		return errors.New("这台电脑没有 WebView2 运行时：Win11 自带，Win10 请安装新版 Microsoft Edge 后重试")
	} else {
		// 回填到自检元信息：selfcheck 读 meta.WebView2 判定运行时是否就绪，
		// 不回填的话自检永远亮红叉（即使控件已经正常跑起来）。
		meta.WebView2 = v
		logInfo("WebView2 运行时 %s", v)
	}

	hr := wv2.CreateCoreWebView2EnvironmentWithOptions("", opts.UserData, nil,
		wv2.NewICoreWebView2CreateCoreWebView2EnvironmentCompletedHandlerByFunc(
			func(code com.Error, env *wv2.ICoreWebView2Environment) com.Error {
				if code != 0 || env == nil {
					fatalBox("创建 WebView2 环境失败", fmt.Errorf("HRESULT %d", code))
					win32.PostQuitMessage(0)
					return 0
				}
				logInfo("WebView2 环境就绪")

				if hr := env.CreateCoreWebView2Controller(gHwnd,
					wv2.NewICoreWebView2CreateCoreWebView2ControllerCompletedHandlerByFunc(
						func(code com.Error, ctrl *wv2.ICoreWebView2Controller) com.Error {
							// 回调内先建临时 scope：handler 登记、回调退出时释放，
							// 与 go-webview2 官方示例一致。
							defer com.NewScope().Leave()
							if code != 0 || ctrl == nil {
								fatalBox("创建 WebView2 控制器失败", fmt.Errorf("HRESULT %d", code))
								win32.PostQuitMessage(0)
								return 0
							}
							setupController(ctrl)
							return 0
						}, true)); hr != 0 {
					fatalBox("CreateCoreWebView2Controller 失败", fmt.Errorf("HRESULT %d", hr))
					win32.PostQuitMessage(0)
				}
				return 0
			}, true))
	if hr != 0 {
		return fmt.Errorf("CreateCoreWebView2EnvironmentWithOptions 返回 HRESULT %d", hr)
	}
	return nil
}

// setupController 控制器到手后的全部装配工作。
func setupController(ctrl *wv2.ICoreWebView2Controller) {
	gCtrl = ctrl
	// 外部 COM 指针必须由进程级 scope 持有并 AddRef：否则回调一返回，
	// WebView2 侧 Release 后对象销毁，后面 WM_SIZE 调 SetBounds 就会踩野指针。
	if gScope != nil {
		gScope.AddComPtr(gCtrl, true)
	}
	ctrl.SetIsVisible(win32.TRUE)
	var rc win32.RECT
	win32.GetClientRect(gHwnd, &rc)
	ctrl.SetBounds(wv2.TagRECT{Left: 0, Top: 0, Right: rc.Right, Bottom: rc.Bottom})

	var web *wv2.ICoreWebView2
	if hr := ctrl.GetCoreWebView2(&web); hr != 0 || web == nil {
		fatalBox("获取 CoreWebView2 失败", fmt.Errorf("HRESULT %d", hr))
		win32.PostQuitMessage(0)
		return
	}
	gWeb = web
	if gScope != nil {
		gScope.AddComPtr(gWeb, true)
	}

	// 外观与能力开关：关掉网页味最重的几项（右键菜单、状态栏），
	// 开发者工具保留，方便以后排查前端问题。
	var settings *wv2.ICoreWebView2Settings
	if hr := web.GetSettings(&settings); hr == 0 && settings != nil {
		settings.SetIsWebMessageEnabled(win32.TRUE)
		settings.SetAreDefaultContextMenusEnabled(win32.FALSE)
		settings.SetIsStatusBarEnabled(win32.FALSE)
		settings.SetAreDevToolsEnabled(win32.TRUE)
		settings.SetIsZoomControlEnabled(win32.FALSE)
	}

	// 前端发来的消息 → 桥
	var token wv2.EventRegistrationToken
	if hr := web.Add_WebMessageReceived(
		wv2.NewICoreWebView2WebMessageReceivedEventHandlerByFunc(
			func(_ *wv2.ICoreWebView2, args *wv2.ICoreWebView2WebMessageReceivedEventArgs) com.Error {
				var pw win32.PWSTR
				if e := args.GetWebMessageAsJson(&pw); e != 0 || pw == nil {
					logWarn("读取前端消息失败：%v", e)
					return 0
				}
				raw := win32.PwstrToStr(pw)
				win32.CoTaskMemFree(unsafe.Pointer(pw))
				GetBridge().HandleRaw(raw)
				return 0
			}, true), &token); hr != 0 {
		fatalBox("注册消息回调失败", fmt.Errorf("HRESULT %d", hr))
	}

	// 导航完成 → 显示窗口
	var tok2 wv2.EventRegistrationToken
	if hr := web.Add_NavigationCompleted(
		wv2.NewICoreWebView2NavigationCompletedEventHandlerByFunc(
			func(_ *wv2.ICoreWebView2, args *wv2.ICoreWebView2NavigationCompletedEventArgs) com.Error {
				var ok win32.BOOL
				var st int32
				args.GetIsSuccess(&ok)
				args.GetWebErrorStatus(&st)
				if ok == win32.TRUE {
					logInfo("界面加载完成")
				} else {
					logErr("界面加载失败 webErrorStatus=%d", st)
				}
				// 无论成败都显示窗口：失败时用户能看到诊断页，比隐身好
				win32.ShowWindow(gHwnd, win32.SW_SHOW)
				win32.UpdateWindow(gHwnd)
				return 0
			}, true), &tok2); hr != 0 {
		fatalBox("注册导航回调失败", fmt.Errorf("HRESULT %d", hr))
	}

	// 桥的出站投递：必须切到 UI 线程再调 PostWebMessageAsJson
	GetBridge().SetPoster(func(js string) {
		postUI(func() {
			if gWeb != nil {
				gWeb.PostWebMessageAsJson(js)
			}
		})
	})

	logInfo("灌入前端（%d 字节）", len(indexHTML))
	web.NavigateToString(indexHTML)

	// 兜底：万一 NavigationCompleted 没来（极少见），5 秒后也把窗口亮出来
	time.AfterFunc(5*time.Second, func() {
		postUI(func() {
			win32.ShowWindow(gHwnd, win32.SW_SHOW)
			win32.UpdateWindow(gHwnd)
		})
	})
}

// msgLoop 标准消息循环，直到 WM_QUIT。
func msgLoop() {
	var msg win32.MSG
	for {
		ret, _ := win32.GetMessageW(&msg, 0, 0, 0)
		if ret == 0 || ret == -1 {
			break
		}
		win32.TranslateMessage(&msg)
		win32.DispatchMessageW(&msg)
	}
	logInfo("消息循环结束，退出")
}

// WebView2Version 返回本机 WebView2 运行时版本；未安装时为空串。
func WebView2Version() string {
	// LazyProc.Addr() 在找不到 DLL 时是 panic 而不是返回错误，这里必须自己兜住，
	// 否则「没装运行时」会被表现成进程直接消失。
	var v string
	func() {
		defer func() {
			if r := recover(); r != nil {
				bootLog("读取 WebView2 版本时 panic：%v", r)
				v = ""
			}
		}()
		wv2.GetAvailableCoreWebView2BrowserVersionString("", &v)
	}()
	return v
}

// fatalBox 用系统弹窗告知启动期错误。GUI 程序没有控制台，
// 只说「一闪就没了」是最难查的情况，所以弹窗里连日志路径一起给。
func fatalBox(title string, err error) {
	logErr("%s：%v", title, err)
	text := err.Error()
	if meta.LogPath != "" {
		text += "\r\n\r\n详细日志：" + meta.LogPath
	}
	showFatal(title, text)
}
