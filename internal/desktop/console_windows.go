//go:build windows

package desktop

// 控制台与崩溃输出的 Windows 侧实现。
//
// 关键前提：本程序是 console 子系统。原因是要保留命令行用法（BaiduPCS-Go ls / 等）。
// 代价是双击时 Windows 会分配一个控制台窗口，程序退出后黑框消失——
// 用户看到的就是「一闪而过」。这里做两件事：
//   1) 双击启动（无参数且非 CLI 模式）时释放控制台，黑框不再闪；
//   2) 释放之前先把 stderr 指向日志文件，这样即使 Go runtime panic，
//      堆栈也会落盘，而不是跟着控制台一起蒸发。

import (
	"os"

	"github.com/zzl/go-win32api/v2/win32"
)

// RedirectStderr 把 stderr（fd 2）改指向日志文件。
// 必须用 SetStdHandle：Go 的 panic 输出走的是 fd 2 的系统句柄，
// 只替换 os.Stderr 变量是拦不住的。
func RedirectStderr(path string) {
	if err := os.MkdirAll(dirOf(path), 0o755); err != nil {
		return
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return
	}
	// 保留引用：句柄被关掉的话重定向就失效了
	stderrFile = f
	if ok, _ := win32.SetStdHandle(win32.STD_ERROR_HANDLE, win32.HANDLE(f.Fd())); ok == win32.FALSE {
		// 失败也不致命：日志还在，只是 panic 堆栈进不去
		return
	}
	os.Stderr = f
}

// HideConsoleIfGuiLaunch 判断这次是不是「双击启动」，是就释放控制台。
// 判据：没有任何命令行参数，且没设置 BAIDUPCS_GO_CLI。
// 有参数（ls / desktop / help 等）说明是在命令行里用，控制台必须留着。
func HideConsoleIfGuiLaunch(args []string) {
	if len(args) > 1 || os.Getenv("BAIDUPCS_GO_CLI") != "" {
		return
	}
	win32.FreeConsole()
}

// showFatal 弹系统消息框。GUI 程序没有控制台，不弹窗用户就只知道「闪了一下」。
func showFatal(title, text string) {
	win32.MessageBoxW(0, win32.StrToPwstr(text), win32.StrToPwstr("BaiduPCS-X2 - "+title), win32.MB_OK|win32.MB_ICONERROR|win32.MB_TOPMOST)
}
