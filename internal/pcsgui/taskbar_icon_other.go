//go:build !windows

package pcsgui

// startTaskbarIconGuard 非 Windows 平台无 Win32 窗口，空实现。
// 图标由系统桌面环境按 .desktop / favicon 自行处理。
func startTaskbarIconGuard(stopCh <-chan struct{}) { _ = stopCh }
