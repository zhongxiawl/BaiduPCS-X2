//go:build !windows

package desktop

// 非 Windows 平台没有 WebView2，桌面外壳不存在。
// 这里保留同名符号，让 internal/desktop 能在 Linux 上编译与跑单测
// （桥协议、业务方法都是平台无关的，可以在 CI 里直接验证）。

import "errors"

// ErrUnsupported 在非 Windows 平台调用 Run 时返回。
var ErrUnsupported = errors.New("桌面外壳仅支持 Windows")

// Run 非 Windows 平台不支持。
func Run(_ Options) error { return ErrUnsupported }

// fatalBox 非 Windows 平台只写日志。
func fatalBox(title string, err error) {
	logErr("%s: %v", title, err)
}

// WebView2Version 非 Windows 平台返回空串。
func WebView2Version() string { return "" }
