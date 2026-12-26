//go:build !windows

package desktop

import "os/exec"

// applyChildAttrs 非 Windows 桩：无控制台隐藏需求，便于在 Linux 上编译与单测。
func applyChildAttrs(cmd *exec.Cmd) {}
