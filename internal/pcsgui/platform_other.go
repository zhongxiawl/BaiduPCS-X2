//go:build !windows

package pcsgui

import (
	"errors"
	"os"
	"os/exec"
	"runtime"
	"syscall"
	"time"
)

// 非 Windows 平台的桩实现，便于在 Linux / macOS 上开发调试与自动化测试。

func hideOwnConsole() {}

func setChildAttrs(cmd *exec.Cmd) {}

// processAlive 判断指定 PID 是否存活（非 Windows：kill -0 探测）。
func processAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	return syscall.Kill(pid, 0) == nil
}

func killProcessTree(pid int) {
	_ = syscall.Kill(pid, syscall.SIGKILL)
}

// gracefulKill 先发 SIGTERM，宽限 1.5 秒仍存活再 SIGKILL。
// 注意：子进程 reap 只由 waitLoop 的 cmd.Wait 负责，这里绝不重复调用 Wait
// （exec.Cmd.Wait 不能并发调用，否则触发数据竞态）。
func gracefulKill(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	pid := cmd.Process.Pid
	_ = cmd.Process.Signal(syscall.SIGTERM)
	go func() {
		time.Sleep(1500 * time.Millisecond)
		if processAlive(pid) {
			killProcessTree(pid)
		}
	}()
}

// closeStaleBrowserProfiles 非 Windows 桩：无专用浏览器进程需要清理。
func closeStaleBrowserProfiles() {}

func launchLoginBrowser(_, _ string) (int, *exec.Cmd, error) {
	return 0, nil, errors.New("浏览器自动登录仅支持 Windows，当前平台请手动粘贴 Cookie")
}

func openAppWindow(url, _ string) error { return openURL(url) }

// focusExistingAppWindow 非 Windows 桩：无既有窗口可聚焦，返回 false 走默认开窗。
func focusExistingAppWindow(_ int) bool { return false }

func openURL(url string) error {
	var name string
	var args []string
	switch runtime.GOOS {
	case "darwin":
		name, args = "open", []string{url}
	default:
		if os.Getenv("DISPLAY") == "" && os.Getenv("WAYLAND_DISPLAY") == "" {
			return errors.New("无图形环境，无法打开浏览器")
		}
		name, args = "xdg-open", []string{url}
	}
	cmd := exec.Command(name, args...)
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	return nil
}

func openFolder(dir string) error {
	if st, err := os.Stat(dir); err != nil || !st.IsDir() {
		return errors.New("目录不存在: " + dir)
	}
	return openURL(dir)
}

func pickFiles(_ string, _ bool) ([]string, error) {
	return nil, errors.New("系统文件选择对话框仅支持 Windows，请直接在输入框中填写绝对路径")
}

// readClipboardText 非 Windows 桩返回空串。
func readClipboardText() string { return "" }

// onClipboardChange 剪贴板变化回调桩：Windows 由托盘窗口监听 WM_CLIPBOARDUPDATE 触发，
// 非 Windows 平台无对应 Win32 监听，留空变量保证编译链接一致。
var onClipboardChange func()

// 非 Windows 平台没有任何地方调用该回调（剪贴板监听只在 Windows 托盘窗口里注册），
// 这里显式引用一次，避免「声明未使用」的静态检查告警干扰真实问题排查。
var _ = onClipboardChange

// StartTray 非 Windows 桩：不提供托盘，返回 false。
func StartTray(_ TrayHandlers) bool { return false }

// StopTray 非 Windows 桩：无托盘线程需要退出。
func StopTray() {}

// SystemDarkMode 返回系统是否为深色外观；非 Windows 桩返回浅色。
func SystemDarkMode() bool { return false }

func pickFolder(_ string) (string, error) {
	return "", errors.New("系统文件夹选择对话框仅支持 Windows，请直接在输入框中填写绝对路径")
}
