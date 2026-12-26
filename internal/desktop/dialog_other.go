//go:build !windows

package desktop

// 非 Windows 平台的选择器桩：本地文件 / 目录对话框只在 Windows 可用，
// 此桩保证 Linux 上可编译、可跑单测。

import "errors"

// pickLocalFiles 非 Windows 桩。
func pickLocalFiles(title string, multiple bool) ([]string, error) {
	return nil, errors.New("仅 Windows 支持本地文件选择")
}

// pickLocalFolder 非 Windows 桩。
func pickLocalFolder(title string) (string, error) {
	return "", errors.New("仅 Windows 支持目录选择")
}
