//go:build windows

package pcsgui

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

var (
	kernel32                  = syscall.NewLazyDLL("kernel32.dll")
	user32                    = syscall.NewLazyDLL("user32.dll")
	procGetConsoleWindow      = kernel32.NewProc("GetConsoleWindow")
	procGetConsoleProcessList = kernel32.NewProc("GetConsoleProcessList")
	procShowWindow            = user32.NewProc("ShowWindow")
	// 既有窗口枚举 / 前台激活相关 Win32 过程（托盘唤起复用既有 --app 窗口用）
	procEnumWindows    = user32.NewProc("EnumWindows")
	procEnumGetPid     = user32.NewProc("GetWindowThreadProcessId")
	procEnumIsVisible  = user32.NewProc("IsWindowVisible")
	procEnumIsIconic   = user32.NewProc("IsIconic")
	procEnumShowWin    = user32.NewProc("ShowWindow")
	procEnumGetTextLen = user32.NewProc("GetWindowTextLengthW")
	procEnumGetText    = user32.NewProc("GetWindowTextW")
	procBringToTop     = user32.NewProc("BringWindowToTop")
)

// readClipboardText 读取系统剪贴板中的 Unicode 文本；读不到返回空串。
// 走 Win32 直接读，不经过浏览器 Clipboard API，因此不会弹剪贴板授权框。
func readClipboardText() string {
	const cfUnicodeText = 13
	openClip := user32.NewProc("OpenClipboard")
	closeClip := user32.NewProc("CloseClipboard")
	getData := user32.NewProc("GetClipboardData")
	globalLock := kernel32.NewProc("GlobalLock")
	globalUnlock := kernel32.NewProc("GlobalUnlock")

	if ret, _, _ := openClip.Call(0); ret == 0 {
		return ""
	}
	defer closeClip.Call()
	h, _, _ := getData.Call(cfUnicodeText)
	if h == 0 {
		return ""
	}
	ptr, _, _ := globalLock.Call(h)
	if ptr == 0 {
		return ""
	}
	defer globalUnlock.Call(h)
	return windows.UTF16PtrToString((*uint16)(unsafe.Pointer(ptr)))
}

// SystemDarkMode 读取 Windows 个性化设置：AppsUseLightTheme=0 为深色，1 为浅色；
// 读不到时按浅色处理。直接读注册表，不依赖 Edge / 浏览器自身的外观设置。
func SystemDarkMode() bool {
	k, err := registry.OpenKey(registry.CURRENT_USER,
		`Software\Microsoft\Windows\CurrentVersion\Themes\Personalize`, registry.QUERY_VALUE)
	if err != nil {
		return false
	}
	defer k.Close()
	v, _, err := k.GetIntegerValue("AppsUseLightTheme")
	if err != nil {
		return false
	}
	return v == 0
}

// hideOwnConsole 隐藏控制台窗口。
// 仅当"控制台只被本进程使用"时才隐藏（即双击 exe、快捷方式启动）；
// 如果是在 cmd / PowerShell 里敲命令启动（控制台上还有 cmd 本身），则不动它，
// 避免把用户自己的终端窗口一起藏掉。
func hideOwnConsole() {
	hwnd, _, _ := procGetConsoleWindow.Call()
	if hwnd == 0 {
		return
	}
	var pids [8]uint32
	n, _, _ := procGetConsoleProcessList.Call(uintptr(unsafe.Pointer(&pids[0])), uintptr(len(pids)))
	if n == 1 {
		_, _, _ = procShowWindow.Call(hwnd, 0) // SW_HIDE
	}
}

// setChildAttrs 让子进程以 CREATE_NO_WINDOW 方式运行：不弹黑框，标准输出仍可通过管道读取
func setChildAttrs(cmd *exec.Cmd) {
	const createNoWindow = 0x08000000
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: createNoWindow}
}

// 浏览器脱离标志位（Windows CreateProcess dwCreationFlags）
const (
	detachedProcess = 0x00000008 // DETACHED_PROCESS：不继承父进程控制台
	newProcessGroup = 0x00000200 // CREATE_NEW_PROCESS_GROUP：独立进程组
)

// processAlive 判断指定 PID 的进程是否仍在运行（P0-6 单实例锁兜底）。
// 打开 PROCESS_QUERY_LIMITED_INFORMATION 句柄并读取退出码：STILL_ACTIVE(259) 即存活。
func processAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return false
	}
	defer windows.CloseHandle(h)
	var exitCode uint32
	if err := windows.GetExitCodeProcess(h, &exitCode); err != nil {
		return false
	}
	const stillActive = 259 // STILL_ACTIVE
	return exitCode == stillActive
}

func killProcessTree(pid int) {
	k := exec.Command("taskkill", "/F", "/T", "/PID", strconv.Itoa(pid))
	setChildAttrs(k)
	_ = k.Run()
}

// gracefulKill 先正常终止（不带 /F），宽限 1.5 秒仍存活再强杀进程树。
// 注意：子进程 reap 只由 waitLoop 的 cmd.Wait 负责，这里绝不重复调用 Wait
// （exec.Cmd.Wait 不能并发调用，否则触发数据竞态）。
func gracefulKill(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	pid := cmd.Process.Pid
	soft := exec.Command("taskkill", "/PID", strconv.Itoa(pid))
	setChildAttrs(soft)
	_ = soft.Run()

	go func() {
		time.Sleep(1500 * time.Millisecond)
		if processAlive(pid) {
			killProcessTree(pid)
		}
	}()
}

var browserRelPaths = []string{
	`Microsoft\Edge\Application\msedge.exe`,
	`Google\Chrome\Application\chrome.exe`,
	`Chromium\Application\chrome.exe`,
}

func findBrowser() string {
	roots := []string{os.Getenv("ProgramFiles(x86)"), os.Getenv("ProgramFiles"), os.Getenv("LocalAppData")}
	for _, root := range roots {
		if root == "" {
			continue
		}
		for _, rel := range browserRelPaths {
			p := filepath.Join(root, rel)
			if st, err := os.Stat(p); err == nil && !st.IsDir() {
				return p
			}
		}
	}
	// 环境变量缺失（个别服务 / 受限会话）时，用系统默认安装路径兜底，避免找不到浏览器。
	fallback := []string{
		`C:\Program Files (x86)\Microsoft\Edge\Application\msedge.exe`,
		`C:\Program Files\Microsoft\Edge\Application\msedge.exe`,
		`C:\Program Files\Google\Chrome\Application\chrome.exe`,
		`C:\Program Files (x86)\Google\Chrome\Application\chrome.exe`,
	}
	for _, p := range fallback {
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p
		}
	}
	for _, name := range []string{"msedge.exe", "chrome.exe"} {
		if p, err := exec.LookPath(name); err == nil {
			return p
		}
	}
	return ""
}

// closeStaleBrowserProfiles 启动前清理上一轮残留、绑定本程序专用浏览器配置目录的
// Edge/Chrome 进程。旧实例占着同一个 user-data-dir 时，新的 --app 窗口会被既有
// 实例复用/吞掉而不弹出；只按命令行里的 gui_browser_profile / gui_login_profile 匹配，
// 不影响用户日常浏览器。PS 调用加 3 秒超时兜底，避免极端情况下清理阻塞主流程导致窗口不弹出。
func closeStaleBrowserProfiles() {
	script := `$ps = Get-CimInstance Win32_Process -Filter "Name='msedge.exe' OR Name='chrome.exe'" | Where-Object { $_.CommandLine -match 'gui_browser_profile|gui_login_profile' }; foreach ($p in $ps) { Stop-Process -Id $p.ProcessId -Force -ErrorAction SilentlyContinue }`
	done := make(chan error, 1)
	go func() {
		cmd := exec.Command("powershell", "-NoProfile", "-Command", script)
		setChildAttrs(cmd)
		done <- cmd.Run()
	}()
	select {
	case err := <-done:
		if err != nil {
			logWarn("残留浏览器清理返回错误: %v", err)
		}
	case <-time.After(3 * time.Second):
		logWarn("残留浏览器清理超过 3 秒，跳过继续")
	}
}

// openAppWindow 用 Edge / Chrome 的 --app 模式打开独立窗口（无地址栏、无标签页、独立任务栏图标）
func openAppWindow(url, profileDir string) error {
	logInfoKV("openAppWindow 进入", map[string]any{"url": url, "profile": profileDir})
	browser := findBrowser()
	if browser == "" {
		return errors.New("未找到 Edge / Chrome")
	}
	args := []string{
		"--app=" + url,
		"--user-data-dir=" + profileDir,
		"--window-size=1380,900",
		"--no-first-run",
		"--no-default-browser-check",
		"--disable-background-mode",
		"--disable-extensions",
		"--disable-component-extensions-with-background-pages",
		"--disable-features=msEdgeFirstRunExperience",
	}
	cmd := exec.Command(browser, args...)
	// 不继承父进程（隐藏控制台）的标准句柄，避免浏览器读到失效 stdio；输出直接丢弃。
	cmd.Stdin = nil
	cmd.Stdout = io.Discard
	cmd.Stderr = io.Discard
	// 浏览器作为独立进程脱离本程序控制台 / 进程组：避免跟随父进程控制台隐藏或被组内退出影响。
	// 注意：这里绝不能置 HideWindow=true——它会把 STARTUPINFO.wShowWindow 设为 SW_HIDE，
	// 并带上 STARTF_USESHOWWINDOW，Edge/Chrome 的 --app 主窗口会被一并隐藏（进程驻留但
	// 没有任何可见窗口、MainWindowHandle=0）。GUI 子进程只需要脱离控制台，不需要隐藏窗口。
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: detachedProcess | newProcessGroup,
	}
	logInfoKV("打开浏览器窗口", map[string]any{"browser": browser, "profile": profileDir})
	if err := cmd.Start(); err != nil {
		logWarn("启动浏览器失败: %v", err)
		return err
	}
	// 启动后留 1.2 秒做存活观察：Edge 启动器若转交既有实例会很快退出（属正常转交），
	// 若直接拉起独立进程则主进程驻留。这里仅记录状态，不做二次查杀。
	go func() {
		_ = cmd.Wait()
		if cmd.Process != nil {
			logInfoKV("浏览器进程退出", map[string]any{"pid": cmd.Process.Pid, "code": cmd.ProcessState.ExitCode()})
		}
	}()
	time.Sleep(1200 * time.Millisecond)
	return nil
}

// browserAppPids 找出命令行绑定本程序专用 profile、且访问指定本地端口的浏览器进程 PID。
// 只匹配 gui_browser_profile / gui_login_profile，不影响用户日常浏览器。
func browserAppPids(port int) []int {
	script := fmt.Sprintf(
		`$ps = Get-CimInstance Win32_Process -Filter "Name='msedge.exe' OR Name='chrome.exe'" | Where-Object { $_.CommandLine -match 'gui_browser_profile|gui_login_profile' -and $_.CommandLine -match '127\.0\.0\.1:%d' }; $ps | ForEach-Object { $_.ProcessId }`,
		port,
	)
	cmd := exec.Command("powershell", "-NoProfile", "-Command", script)
	setChildAttrs(cmd)
	out, err := cmd.Output()
	if err != nil {
		return nil
	}
	var pids []int
	for _, line := range strings.Fields(string(out)) {
		if p, err := strconv.Atoi(line); err == nil {
			pids = append(pids, p)
		}
	}
	return pids
}

// windowTitle 读取顶层窗口的 Unicode 标题文本。
func windowTitle(hwnd uintptr) string {
	n, _, _ := procEnumGetTextLen.Call(hwnd)
	if n == 0 {
		return ""
	}
	buf := make([]uint16, n+1)
	procEnumGetText.Call(hwnd, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	return windows.UTF16ToString(buf)
}

// focusExistingAppWindow 把已存在的本程序 --app 浏览器窗口切到前台；
// 找到并成功激活返回 true，未找到返回 false。托盘点击 / 「显示主窗口」复用既有窗口，
// 不再重复拉起新的 --app 实例。
func focusExistingAppWindow(port int) bool {
	pids := browserAppPids(port)
	if len(pids) == 0 {
		return false
	}
	var target uintptr
	cb := syscall.NewCallback(func(hwnd uintptr, _ uintptr) uintptr {
		var pid uint32
		procEnumGetPid.Call(hwnd, uintptr(unsafe.Pointer(&pid)))
		for _, p := range pids {
			if int(pid) != p {
				continue
			}
			vis, _, _ := procEnumIsVisible.Call(hwnd)
			if vis == 0 {
				continue
			}
			if strings.HasPrefix(windowTitle(hwnd), "BaiduPCS-X2") {
				target = hwnd
				return 0 // 停止枚举
			}
		}
		return 1
	})
	procEnumWindows.Call(cb, 0)
	if target == 0 {
		return false
	}
	const swRestore = 9 // SW_RESTORE：最小化窗口先还原再前置
	if iconic, _, _ := procEnumIsIconic.Call(target); iconic != 0 {
		procEnumShowWin.Call(target, swRestore)
	}
	procBringToTop.Call(target)
	procTraySetForeground.Call(target)
	return true
}

// launchLoginBrowser 启动一个带远程调试端口的独立浏览器实例（独立配置目录，
// 不污染用户日常浏览器），打开百度网盘登录页；返回调试端口与已启动的子进程。
func launchLoginBrowser(loginURL, profileDir string) (debugPort int, cmd *exec.Cmd, err error) {
	browser := findBrowser()
	if browser == "" {
		return 0, nil, errors.New("未找到 Edge / Chrome，无法使用浏览器自动登录，请改用手动 Cookie 登录")
	}
	port, err := freePort()
	if err != nil {
		return 0, nil, err
	}
	_ = os.MkdirAll(profileDir, 0o700)
	cmd = exec.Command(browser,
		"--remote-debugging-port="+strconv.Itoa(port),
		"--user-data-dir="+profileDir,
		"--no-first-run",
		"--no-default-browser-check",
		"--disable-background-mode",
		"--disable-extensions",
		"--disable-component-extensions-with-background-pages",
		"--disable-features=msEdgeFirstRunExperience",
		"--window-size=1100,820",
		loginURL,
	)
	if err = cmd.Start(); err != nil {
		return 0, nil, err
	}
	return port, cmd, nil
}

// openURL 用系统默认浏览器打开（rundll32 属于 GUI 子系统，不会闪出控制台窗口）
func openURL(url string) error {
	cmd := exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	return nil
}

func openFolder(dir string) error {
	if st, err := os.Stat(dir); err != nil || !st.IsDir() {
		return fmt.Errorf("目录不存在: %s", dir)
	}
	cmd := exec.Command("explorer.exe", dir)
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	return nil
}

func runPowerShell(script string) (string, error) {
	cmd := exec.Command("powershell.exe", "-NoProfile", "-STA", "-WindowStyle", "Hidden", "-Command", script)
	setChildAttrs(cmd)
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("调用系统对话框失败: %v", err)
	}
	return strings.ReplaceAll(string(out), "\r", ""), nil
}

// 说明：脚本里全部使用单引号字符串，避免与 -Command 参数转义冲突；
// [Console]::OutputEncoding 设为 UTF-8，保证中文路径经管道传给 Go 不乱码。
func pickFiles(title string, multiple bool) ([]string, error) {
	t := strings.ReplaceAll(title, "'", "''")
	multi := "$true"
	if !multiple {
		multi = "$false"
	}
	script := "[Console]::OutputEncoding=[System.Text.Encoding]::UTF8; " +
		"Add-Type -AssemblyName System.Windows.Forms; " +
		"$owner=New-Object System.Windows.Forms.Form; $owner.TopMost=$true; $owner.ShowInTaskbar=$false; $owner.Opacity=0; $owner.Show(); $owner.Activate(); " +
		"$d=New-Object System.Windows.Forms.OpenFileDialog; " +
		"$d.Title='" + t + "'; $d.Multiselect=" + multi + "; $d.CheckFileExists=$true; $d.RestoreDirectory=$true; " +
		"$r=$d.ShowDialog($owner); $owner.Close(); " +
		"if($r -eq [System.Windows.Forms.DialogResult]::OK){ [Console]::Out.Write(($d.FileNames -join [string][char]10)) }"
	out, err := runPowerShell(script)
	if err != nil {
		return nil, err
	}
	paths := make([]string, 0, 4)
	for _, line := range strings.Split(out, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			paths = append(paths, line)
		}
	}
	return paths, nil
}

func pickFolder(title string) (string, error) {
	t := strings.ReplaceAll(title, "'", "''")
	script := "[Console]::OutputEncoding=[System.Text.Encoding]::UTF8; " +
		"Add-Type -AssemblyName System.Windows.Forms; " +
		"$owner=New-Object System.Windows.Forms.Form; $owner.TopMost=$true; $owner.ShowInTaskbar=$false; $owner.Opacity=0; $owner.Show(); $owner.Activate(); " +
		"$d=New-Object System.Windows.Forms.FolderBrowserDialog; " +
		"$d.Description='" + t + "'; $d.ShowNewFolderButton=$true; " +
		"$r=$d.ShowDialog($owner); $owner.Close(); " +
		"if($r -eq [System.Windows.Forms.DialogResult]::OK){ [Console]::Out.Write($d.SelectedPath) }"
	out, err := runPowerShell(script)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(strings.ReplaceAll(out, "\n", "")), nil
}
