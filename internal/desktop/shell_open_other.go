//go:build !windows

package desktop

// 非 Windows 桩：资源管理器打开目录仅 Windows 可用，保证 Linux 可编译、可跑单测。

import "errors"

// openLocalFolder 非 Windows 桩。
func openLocalFolder(dir string) error {
	return errors.New("仅 Windows 支持打开本地目录")
}
