package desktop

// 启动期诊断。
//
// 背景：这个程序是 console 子系统（为了保留命令行用法），双击启动时 Windows 会给它
// 开一个控制台，程序一退出黑框就消失——用户看到的就是「一闪而过」，什么原因都不知道。
// 所以启动链路上每一步都必须留下痕迹，而且是「最早的那一步也要留」：
// 本文件的函数不依赖 pcsconfig、不依赖 GUI 框架，只用 os 和一个文件句柄。

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"time"
)

// BootDir 按与 pcsconfig 相同的规则推导配置目录，
// 但不调用它——因为 Bootstrap 要在 pcsconfig 初始化之前就能用。
func BootDir() string {
	if d := os.Getenv("BAIDUPCS_GO_CONFIG_DIR"); d != "" {
		if filepath.IsAbs(d) {
			return d
		}
	}
	if runtime.GOOS == "windows" {
		if appData := os.Getenv("APPDATA"); appData != "" {
			return filepath.Join(appData, "BaiduPCS-Go")
		}
	}
	if home := os.Getenv("HOME"); home != "" {
		return filepath.Join(home, ".config", "BaiduPCS-Go")
	}
	return "."
}

// BootLogPath 本次运行的日志文件。
func BootLogPath() string { return filepath.Join(BootDir(), "desktop.log") }

// bootLog 直接追加写，不走 log 包：panic 时也要能写出去，
// 而且绝不能因为日志初始化失败把启动搞挂（写失败就算了）。
func bootLog(format string, args ...any) {
	path := BootLogPath()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return
	}
	defer f.Close()
	line := fmt.Sprintf("[%s] %s\n", time.Now().Format("2006-01-02 15:04:05.000"), fmt.Sprintf(format, args...))
	_, _ = f.WriteString(line)
}

// BootLog 给 main 用的启动埋点（首个埋点必须写在 main 第一行）。
func BootLog(format string, args ...any) { bootLog(format, args...) }

// ReportFatal 把致命错误写进日志并弹窗告诉用户，而不是让进程静默消失。
func ReportFatal(title string, err error) {
	msg := "未知错误"
	if err != nil {
		msg = err.Error()
	}
	bootLog("致命错误 [%s]：%s", title, msg)
	showFatal(title, msg+"\n\n日志："+BootLogPath())
}
