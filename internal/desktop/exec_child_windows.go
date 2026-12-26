//go:build windows

package desktop

import (
	"os/exec"
	"syscall"
)

// applyChildAttrs 让子进程以 CREATE_NO_WINDOW 方式运行：不弹黑框，
// 标准输出仍通过管道归集到任务日志。
func applyChildAttrs(cmd *exec.Cmd) {
	const createNoWindow = 0x08000000
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: createNoWindow}
}
