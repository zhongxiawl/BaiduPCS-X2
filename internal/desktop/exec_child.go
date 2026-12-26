package desktop

// 子进程执行器的公共部分：环境白名单过滤 + 命令构造。
//
// 为什么用子进程而不是直接在进程内调 pcscommand.RunUpload/RunDownload：
// 上游这两个函数内部会 signal.Notify 劫持中断信号、失败时 os.Exit，且进度只
// 打印到 stdout，没有回调接口。直接在桌面进程内调用会劫持整个主进程、退出即
// 崩溃，也拿不到进度。因此沿用旧 GUI 已验证的模型：fork 一份本程序自身作为
// CLI 子进程，跑 download/upload 子命令，父进程归集其输出、按退出码判定成败。

import (
	"os"
	"os/exec"
	"strings"
)

// childEnvAllow 子进程环境变量白名单。
// 只透传系统运行必需变量与本程序自身约定变量，不全量继承父进程环境，
// 避免父进程环境里的敏感变量（代理密钥、厂商令牌等）被带入一次性 CLI 子进程。
var childEnvAllow = map[string]struct{}{
	// Windows / POSIX 运行基础
	"PATH":                   {},
	"SystemRoot":             {},
	"SystemDrive":            {},
	"ComSpec":                {},
	"TEMP":                   {},
	"TMP":                    {},
	"USERPROFILE":            {},
	"HOME":                   {},
	"HOMEDRIVE":              {},
	"HOMEPATH":               {},
	"APPDATA":                {},
	"LOCALAPPDATA":           {},
	"ProgramData":            {},
	"ProgramFiles":           {},
	"ProgramFiles(x86)":      {},
	"ProgramW6432":           {},
	"USERNAME":               {},
	"USERDOMAIN":             {},
	"COMPUTERNAME":           {},
	"OS":                     {},
	"NUMBER_OF_PROCESSORS":   {},
	"PROCESSOR_ARCHITECTURE": {},
	"LOGONSERVER":            {},
	"TZ":                     {},
	"LANG":                   {},
	"LC_ALL":                 {},
	// 本程序自身约定变量：配置目录覆盖、调试日志开关
	"BAIDUPCS_GO_CONFIG_DIR": {},
	"BAIDUPCS_GO_VERBOSE":    {},
}

// childEnv 按白名单过滤当前环境，末尾追加 CLI 模式标记（确保子进程不回落到 GUI 兜底）。
func childEnv() []string {
	out := make([]string, 0, len(childEnvAllow)+1)
	for _, kv := range os.Environ() {
		eq := strings.IndexByte(kv, '=')
		if eq <= 0 {
			continue
		}
		if _, ok := childEnvAllow[kv[:eq]]; ok {
			out = append(out, kv)
		}
	}
	out = append(out, "BAIDUPCS_GO_CLI=1")
	return out
}

// newChildCmd 构造跑本程序 CLI 子命令的子进程；命令行参数由调用方给出。
func newChildCmd(args []string) (*exec.Cmd, error) {
	exe, err := os.Executable()
	if err != nil || exe == "" {
		exe = os.Args[0]
	}
	cmd := exec.Command(exe, args...)
	cmd.Stdin = nil
	cmd.Env = childEnv()
	applyChildAttrs(cmd)
	return cmd, nil
}
