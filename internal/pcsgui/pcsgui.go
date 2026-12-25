// Package pcsgui 为 BaiduPCS-X2（二代，基于上游 qjfoidnh/BaiduPCS-Go 二次修改）提供桌面图形界面。
//
// 设计思路（零第三方 GUI 依赖，纯 Go 标准库）：
//  1. 内嵌一个单页 Web 界面（assets/ 下的 HTML/CSS/JS），由仅监听 127.0.0.1 的本地 HTTP 服务提供，
//     并使用随机 token 鉴权，外部网络无法访问；
//  2. Windows 下自动寻找系统自带的 Edge（或 Chrome），以 --app 模式打开一个没有地址栏、
//     没有标签页的独立窗口，外观与原生桌面程序一致；找不到时回退到默认浏览器；
//  3. 浏览、配额、分享、回收站等"控制面"操作直接调用本仓库的 baidupcs API；
//     下载/上传/转存等"耗时任务"则把本程序自身（原版 CLI）作为隐藏子进程启动，GUI 负责
//     参数拼装、进度解析、日志展示与取消，因此原版所有命令行为完全保留；
//  4. 前端每 2 秒发送一次心跳，窗口被关闭后服务自动退出并清理子进程；
//  5. 再次双击程序时通过 gui.lock 探测到已运行的实例，直接唤起窗口而不会重复启动。
//
// 二次开发导览（本包内文件分工）：
//   - pcsgui.go：Server 生命周期、HTTP 路由挂载、单实例锁、看门狗退出、托盘常驻接入；
//   - api.go：/api/* 接口分发与鉴权、配置读写、SSE 事件流；
//   - tasks.go / tasks_store.go：后台传输任务的排队、子进程调度、进度解析与持久化；
//   - platform_windows.go / platform_other.go：平台相关封装（窗口/对话框/剪贴板/主题），
//     非 Windows 为桩实现，保证跨平台编译与测试；
//   - tray_windows.go：系统托盘（仅 Windows），菜单回调经 TrayHandlers 接到本文件；
//   - loginauto.go / cdp.go：浏览器自动登录，走 CDP 提取百度域名 Cookie；
//   - assets/：内嵌前端（index.html / app.css / app.js），go:embed 打进 exe。
package pcsgui

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/qjfoidnh/BaiduPCS-Go/internal/pcsconfig"
)

//go:embed assets/*
var assetsFS embed.FS

// Options GUI 启动参数
type Options struct {
	Version   string // 程序版本号（仅用于界面展示）
	NoBrowser bool   // 只启动本地服务，不自动打开窗口（调试用）
	KeepAlive bool   // 不因心跳超时自动退出（调试用）
}

// TrayHandlers 系统托盘菜单回调（仅 Windows 托盘生效，其它平台为空实现）
type TrayHandlers struct {
	OnShow      func() // 左键 / “显示主窗口”：唤起主窗口
	OnSettings  func() // “设置”：唤起主窗口并定位到设置页
	OnCancelAll func() // “批量取消任务”：取消所有运行中 / 排队中的任务
	OnRetryAll  func() // “重试全部失败”：重新发起所有失败 / 取消 / 中断任务
	OnQuit      func() // “退出程序”：走优雅退出清理
}

// Server GUI 后台服务
type Server struct {
	version string
	token   string
	port    int
	srv     *http.Server
	tasks   *TaskManager

	// opMu 串行化账号 / 配置 / 工作目录等全局状态的修改
	opMu sync.Mutex

	// cfgMu 保护 GUI 配置只读快照（见 config_snapshot.go）；读接口只取快照，不直接遍历上游全局 Config
	cfgMu   sync.RWMutex
	cfgSnap configSnapshot

	// 浏览器自动登录会话（受 loginAutoMu 保护）
	loginAutoMu sync.Mutex
	loginAuto   *loginAuto

	lastReq  atomic.Int64 // 最近一次请求时间（UnixNano），用于存活判断
	served   atomic.Bool  // 页面是否已被打开过
	conns    atomic.Int64 // 当前存活的 SSE 长连接数（界面窗口打开期间保持 1 条）
	resident atomic.Bool  // 是否托盘常驻：窗口关闭后后端留在后台不自动退出
	baseURL  string       // 本实例的访问地址（带令牌），供托盘唤起窗口复用

	// offlineActive 记录上一轮离线下载列表是否仍有进行中任务；
	// 由「进行中 → 全部收尾」时目录可能已有新文件落地，据此主动失效目录缓存。
	offlineActive atomic.Bool

	bus     *eventBus // SSE 事件总线（P1-1）
	lsCache *lsCache  // 目录列表短 TTL 缓存（P1-2）
	// shares 分享会话缓存（v4.5）：解析一次分享后 shareid/uk/bdstoken 复用 10 分钟，
	// 列目录、子目录钻取、重复转存都不再重新拉分享页。
	shares *shareSessionStore

	stopOnce sync.Once
	stopCh   chan struct{}
}

type lockInfo struct {
	Port    int    `json:"port"`
	Token   string `json:"token"`
	PID     int    `json:"pid"`
	Version string `json:"version"`
}

func (l lockInfo) url() string {
	return fmt.Sprintf("http://127.0.0.1:%d/?k=%s", l.Port, l.Token)
}

func lockFilePath() string {
	return filepath.Join(pcsconfig.GetConfigDir(), "gui.lock")
}

func browserProfileDir() string {
	return filepath.Join(pcsconfig.GetConfigDir(), "gui_browser_profile")
}

// pruneStage 清空拖拽上传的暂存目录（临时文件，重启即清）
func pruneStage() {
	stage := filepath.Join(pcsconfig.GetConfigDir(), "gui_stage")
	if err := os.RemoveAll(stage); err != nil {
		logWarn("清理暂存目录失败: %v", err)
	}
}

// Run 启动图形界面并阻塞直到窗口关闭。
func Run(opts Options) error {
	// 双击启动时控制台窗口是本进程独占的，把它隐藏掉，只留 GUI 窗口
	hideOwnConsole()
	initLogger()
	defer closeLogger()
	logInfo("BaiduPCS-X2 启动，版本 %s", opts.Version)

	lockPath := lockFilePath()
	// 已有实例在运行：直接唤起它的窗口
	if data, err := os.ReadFile(lockPath); err == nil {
		var li lockInfo
		if json.Unmarshal(data, &li) == nil && li.Port > 0 && li.Token != "" {
			if pingInstance(li, 800*time.Millisecond) {
				if err := openAppWindow(li.url(), browserProfileDir()); err != nil {
					_ = openURL(li.url())
				}
				fmt.Println("BaiduPCS-X2 已在运行，已为您唤起窗口。")
				return nil
			}
		}
		_ = os.Remove(lockPath)
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return fmt.Errorf("启动本地服务失败: %w", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	raw := make([]byte, 20)
	if _, err := rand.Read(raw); err != nil {
		return fmt.Errorf("生成访问令牌失败: %w", err)
	}

	exePath, err := os.Executable()
	if err != nil {
		exePath = os.Args[0]
	}

	s := &Server{
		version: opts.Version,
		token:   hex.EncodeToString(raw),
		port:    port,
		tasks:   NewTaskManager(exePath),
		bus:     newEventBus(),
		lsCache: newLsCache(),
		shares:  newShareSessionStore(),
		stopCh:  make(chan struct{}),
	}
	s.tasks.restore() // 恢复上次的历史 / 中断任务
	// 剪贴板变化回调：托盘窗口收到 WM_CLIPBOARDUPDATE 后经总线扇出 clip 事件，
	// 前端收到即按需读一次剪贴板；轮询仍保留为监听未注册时的兜底。
	onClipboardChange = func() { s.bus.publish("clip", nil) }
	s.tasks.setBus(s.bus)
	// 转存改走进程内执行器：不再为每次转存 fork 子进程，省掉冷启动与连接重建。
	s.tasks.transferExec = s.execTransfer
	// 并发上限与自动重试次数统一从只读快照取：原先在调度热路径上直接读上游全局
	// pcsconfig.Config，一旦用户此时在设置页保存配置（写同一结构体）就是数据竞争。
	s.tasks.capFn = func(kind string) int {
		snap := s.snapshot()
		switch kind {
		case "download":
			if snap.MaxDownloadLoad >= 1 {
				return snap.MaxDownloadLoad
			}
		case "upload":
			if snap.MaxUploadLoad >= 1 {
				return snap.MaxUploadLoad
			}
		case "transfer":
			if snap.MaxTransferLoad >= 1 {
				return snap.MaxTransferLoad
			}
			return 3
		}
		return 1
	}
	s.tasks.retryFn = func() int { return s.snapshot().GuiAutoRetry }
	s.refreshConfig() // 构建 GUI 配置只读快照
	pruneStage()      // 清理上次遗留的拖拽暂存目录
	s.lastReq.Store(time.Now().UnixNano())
	s.srv = &http.Server{
		Handler:           s.routes(),
		ReadHeaderTimeout: 15 * time.Second,
		// 不设 ReadTimeout：它覆盖"读到完整请求体"的整段耗时，拖拽上传大文件
		// （/api/upload/stage 走 multipart，几百 MB 到几 GB）必然超过任何固定值，
		// 会被服务端中途掐断连接，前端只看到"暂存失败"。
		// 请求体读取的耗时上限改由按路径分档的 TimeoutHandler 约束（见 routes）。
		IdleTimeout: 120 * time.Second,
	}

	url := fmt.Sprintf("http://127.0.0.1:%d/?k=%s", port, s.token)
	s.baseURL = url
	_ = os.MkdirAll(filepath.Dir(lockPath), 0o700)
	li := lockInfo{Port: port, Token: s.token, PID: os.Getpid(), Version: opts.Version}
	if data, err := json.Marshal(li); err == nil {
		if err := os.WriteFile(lockPath, data, 0o600); err != nil {
			logWarn("写入单实例锁文件失败: %v", err)
		}
	} else {
		logWarn("序列化单实例锁信息失败: %v", err)
	}
	defer os.Remove(lockPath)

	go func() { _ = s.srv.Serve(ln) }()

	// 启动系统托盘（Windows）。托盘常驻后，关闭浏览器窗口后端不自动退出，留在后台；
	// 托盘左键唤起主窗口，右键菜单：显示主窗口 / 设置 / 批量取消任务 / 重试全部失败 / 退出程序。
	if StartTray(TrayHandlers{
		OnShow:      func() { s.reopenWindow("") },
		OnSettings:  func() { s.invokeSettings() },
		OnCancelAll: func() { s.tasks.CancelAll() },
		OnRetryAll:  func() { s.tasks.RetryAllFailed() },
		OnQuit:      func() { s.shutdown() },
	}) {
		s.resident.Store(true)
	} else {
		// 托盘注册中途失败：按非常驻模式运行，关窗后由看门狗自动退出；
		// 具体失败步骤与 Win32 错误码见 gui.log 的「托盘…」记录。
		logErr("系统托盘未注册成功，将按非常驻模式运行（关闭窗口后程序自动退出）")
	}

	if s.resident.Load() {
		fmt.Printf("BaiduPCS-X2 已启动: %s\n(关闭窗口后驻留系统托盘，右键托盘图标可退出)\n", maskToken(url))
	} else {
		fmt.Printf("BaiduPCS-X2 已启动: %s\n(关闭窗口后程序会自动退出)\n", maskToken(url))
	}

	// 清理上一轮残留、绑定本程序专用浏览器配置的进程，避免旧实例占用 profile 导致新窗口不弹出。
	logInfo("流程标记：准备清理残留浏览器进程")
	closeStaleBrowserProfiles()
	logInfo("流程标记：残留浏览器清理完成，准备拉起主窗口")

	if !opts.NoBrowser {
		logInfoKV("流程标记：进入 openAppWindow", map[string]any{"url": url})
		if err := openAppWindow(url, browserProfileDir()); err != nil {
			// 没有 Edge/Chrome 时回退到系统默认浏览器
			logWarn("openAppWindow 失败，回退系统默认浏览器: %v", err)
			if err2 := openURL(url); err2 != nil {
				fmt.Printf("未能自动打开浏览器，请手动在浏览器中访问上面的地址。\n")
			}
		}
	}

	// 控制台里 Ctrl+C 也走优雅退出
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt)
	go func() {
		select {
		case <-sigCh:
			s.shutdown()
		case <-s.stopCh:
		}
	}()

	if !opts.KeepAlive {
		go s.watchdog()
	}
	<-s.stopCh
	s.shutdown()
	// 优雅清理（任务查杀 / 托盘移除 / HTTP 关停）已在 shutdown 中完成。这里强制结束进程，
	// 避免上游或框架残留的非守护 goroutine 让进程挂起，导致退出后 exe 镜像仍被占用、
	// 无法删除或替换（Windows 下只要进程没退出，其加载的 exe 文件就一直被锁）。
	os.Exit(0)
	return nil // 不可达：仅用于满足函数返回类型
}

// reopenWindow 复用既有浏览器配置重新打开主窗口；hash 非空时追加到地址后定位视图。
// 既有窗口在线（SSE 连接存活）时直接把既有 --app 窗口切到前台，不再重复拉起新实例。
func (s *Server) reopenWindow(hash string) {
	u := s.baseURL
	if hash != "" {
		u += hash
	}
	if s.conns.Load() > 0 && focusExistingAppWindow(s.port) {
		return
	}
	if err := openAppWindow(u, browserProfileDir()); err != nil {
		_ = openURL(u)
	}
}

// invokeSettings 从托盘「设置」进入设置视图：
// 界面窗口仍开着时（SSE 长连接存活），经总线推 goto 事件在原窗口内直接切换到设置页，
// 避免 Edge 复用既有 --app 实例后忽略地址栏 fragment；窗口已关闭（无 SSE 连接）时，
// 回退到带 #settings 哈希重新开窗，前端启动时按哈希定位到设置页。
func (s *Server) invokeSettings() {
	s.bus.publish("goto", map[string]string{"view": "settings"})
	if s.conns.Load() == 0 {
		s.reopenWindow("#settings")
	}
}

// watchdog 生命周期看门狗：
//   - 页面打开后，界面会与本地服务保持一条 SSE 长连接（/api/events）；
//     窗口被关闭时连接立刻断开，约 6 秒内无任何请求即自动退出并清理子进程。
//     （不用定时心跳，是因为浏览器会节流后台/最小化窗口的定时器，容易误判）
//   - 若 3 分钟内页面始终没有被打开（例如浏览器启动失败），同样退出，避免后台残留。
//   - 托盘常驻模式下：页面一旦打开过，关闭窗口后留在后台驻留托盘，不再自动退出。
func (s *Server) watchdog() {
	tk := time.NewTicker(2 * time.Second)
	defer tk.Stop()
	start := time.Now()
	var zeroSince time.Time
	for {
		select {
		case <-s.stopCh:
			return
		case now := <-tk.C:
			if !s.served.Load() {
				if now.Sub(start) > 3*time.Minute {
					s.shutdown()
					return
				}
				continue
			}
			if s.resident.Load() {
				// 托盘常驻：窗口关闭后后端继续在后台运行；
				// 空闲回收（P1-6）：无 SSE 连接且无在跑 / 排队任务超过阈值（分钟，0 关闭）后自动退出，
				// 避免关窗后后端与残留子进程长期占内存。
				if idleMin := pcsconfig.Config.GuiIdleExit; idleMin > 0 {
					hasConn := s.conns.Load() > 0
					active := s.tasks.ActiveCount()
					if !hasConn && active == 0 {
						if zeroSince.IsZero() {
							zeroSince = now
						}
						if now.Sub(zeroSince) > time.Duration(idleMin)*time.Minute {
							logInfo("常驻空闲 %d 分钟无任务无窗口，自动退出", idleMin)
							s.shutdown()
							return
						}
					} else {
						zeroSince = time.Time{}
					}
				}
				continue
			}
			last := time.Unix(0, s.lastReq.Load())
			alive := s.conns.Load() > 0 || now.Sub(last) < 1500*time.Millisecond
			if alive {
				zeroSince = time.Time{}
				continue
			}
			if zeroSince.IsZero() {
				zeroSince = now
				continue
			}
			if now.Sub(zeroSince) > 6*time.Second {
				s.shutdown()
				return
			}
		}
	}
}

func (s *Server) shutdown() {
	s.stopOnce.Do(func() {
		logInfo("程序退出，开始清理子进程")
		s.tasks.KillAll()
		s.tasks.FlushPersist() // 强制把防抖未落盘的任务状态写盘
		StopTray()             // 通知托盘线程退出，避免阻塞在消息循环导致进程残留、exe 被占用
		s.killLoginAuto()
		ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
		_ = s.srv.Shutdown(ctx)
		cancel()
		_ = s.srv.Close()
		close(s.stopCh)
		logInfo("已退出")
	})
}

// maskToken 控制台输出时掩码访问令牌，避免完整令牌留在终端历史里。
func maskToken(s string) string {
	if len(s) <= 6 {
		return "******"
	}
	return s[:4] + "…" + s[len(s)-2:]
}

func (s *Server) touch() { s.lastReq.Store(time.Now().UnixNano()) }

func (s *Server) validToken(tok string) bool {
	return len(tok) > 0 && subtle.ConstantTimeCompare([]byte(tok), []byte(s.token)) == 1
}

// cookieName 会话 Cookie 名：首次用查询令牌打开页面后种入 httpOnly Cookie，
// 后续 SSE / 静态资源凭 Cookie 鉴权，令牌不再依赖 URL 查询串。
const cookieName = "pcs_token"

// requestToken 依次从请求头、URL 查询串、httpOnly Cookie 取令牌。
// 头与查询串用于兼容旧链路；Cookie 为会话化后的主要鉴权来源。
func (s *Server) requestToken(r *http.Request) string {
	if h := r.Header.Get("X-PCS-Token"); s.validToken(h) {
		return h
	}
	if k := r.URL.Query().Get("k"); s.validToken(k) {
		return k
	}
	if c, err := r.Cookie(cookieName); err == nil && s.validToken(c.Value) {
		return c.Value
	}
	return ""
}

// setSessionCookie 在页面首次以合法令牌打开时种入会话 Cookie。
// 仅回环 HTTP 访问，故不设 Secure；SameSite=Strict 限制跨站携带，HttpOnly 禁止 JS 读取。
func (s *Server) setSessionCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name:     cookieName,
		Value:    s.token,
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteStrictMode,
	})
}

// routes 注册路由与访问控制
func (s *Server) routes() http.Handler {
	sub, err := fs.Sub(assetsFS, "assets")
	if err != nil {
		panic(err)
	}
	fileServer := http.FileServer(http.FS(sub))

	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		if s.requestToken(r) == "" {
			http.Error(w, "访问令牌无效，请从 BaiduPCS-X2 重新打开窗口。", http.StatusForbidden)
			return
		}
		s.setSessionCookie(w)
		s.served.Store(true)
		s.touch()
		data, err := assetsFS.ReadFile("assets/index.html")
		if err != nil {
			http.Error(w, "界面资源缺失", http.StatusInternalServerError)
			return
		}
		// 静态资源 URL 带上令牌，通过 /assets/ 的鉴权校验
		page := strings.ReplaceAll(string(data), "/assets/app.css", "/assets/app.css?k="+s.token)
		page = strings.ReplaceAll(page, "/assets/app.js", "/assets/app.js?k="+s.token)
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write([]byte(page))
	})
	mux.Handle("/assets/", http.StripPrefix("/assets/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// 静态资源校验令牌：页面注入的 URL 带 ?k=，同会话也可凭 Cookie 通过。
		if s.requestToken(r) == "" {
			http.NotFound(w, r)
			return
		}
		// 禁止目录列举：http.FileServer 对空路径（即 /assets/ 本身）与以 / 结尾的
		// 子目录都会输出整目录文件清单，这里统一 404。
		// 注意 StripPrefix 已把 "/assets/" 削成 ""，所以空串也要判。
		if r.URL.Path == "" || strings.HasSuffix(r.URL.Path, "/") {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Cache-Control", "no-cache")
		fileServer.ServeHTTP(w, r)
	})))
	mux.HandleFunc("/api/", s.handleAPI)

	// 请求处理超时分两档：普通接口 30 秒兜底；上传暂存 / 配置导入给 30 分钟。
	// 统一用 30 秒会把大文件上传半路掐死（TimeoutHandler 到点即写超时响应并丢弃后续）。
	fastHandler := http.TimeoutHandler(mux, 30*time.Second, "请求处理超时")
	slowHandler := http.TimeoutHandler(mux, 30*time.Minute, "请求处理超时")

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// 防 DNS rebinding：只接受本机 Host
		host := r.Host
		if !(strings.HasPrefix(host, "127.0.0.1:") || host == "127.0.0.1" || strings.HasPrefix(host, "localhost:") || host == "localhost") {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		// 所有 API 都必须携带令牌（请求头 / 会话 Cookie；SSE 长连接兼容查询参数 k）
		if strings.HasPrefix(r.URL.Path, "/api/") {
			if s.requestToken(r) == "" {
				writeJSON(w, http.StatusUnauthorized, errResp("未授权的访问"))
				return
			}
		}
		// 安全响应头
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Content-Security-Policy",
			"default-src 'self'; img-src 'self' https: data:; style-src 'self' 'unsafe-inline'; script-src 'self'; connect-src 'self'")

		// SSE 长连接不能加超时（响应流式持续写入），直通；
		// 大包上传 / 配置导入走长超时，其余短接口走 30 秒兜底。
		switch r.URL.Path {
		case "/api/events":
			mux.ServeHTTP(w, r)
		case "/api/upload/stage", "/api/config/import":
			slowHandler.ServeHTTP(w, r)
		default:
			fastHandler.ServeHTTP(w, r)
		}
	})
}

func pingInstance(li lockInfo, timeout time.Duration) bool {
	// PID 兜底：旧进程已崩溃 / 被强杀但锁文件残留时，HTTP 探测可能命中复用端口的
	// 其它监听者；这里先校验记录的 PID 仍然存活，避免僵尸锁导致新实例无法唤起。
	if li.PID > 0 && !processAlive(li.PID) {
		return false
	}
	client := &http.Client{Timeout: timeout}
	req, err := http.NewRequest(http.MethodGet, fmt.Sprintf("http://127.0.0.1:%d/api/ping", li.Port), nil)
	if err != nil {
		return false
	}
	req.Header.Set("X-PCS-Token", li.Token)
	resp, err := client.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return false
	}
	var out struct {
		OK bool `json:"ok"`
	}
	return json.NewDecoder(resp.Body).Decode(&out) == nil && out.OK
}
