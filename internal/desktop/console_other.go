//go:build !windows

package desktop

// 非 Windows 平台的空实现。

// RedirectStderr 非 Windows 平台无需重定向。
func RedirectStderr(path string) {}

// HideConsoleIfGuiLaunch 非 Windows 平台没有需要释放的控制台。
func HideConsoleIfGuiLaunch(args []string) {}

// showFatal 非 Windows 平台只写日志（由 ReportFatal 负责）。
func showFatal(title, text string) {}
