package pcsgui

import (
	"os"
	"strings"
	"testing"
)

// TestChildEnvWhitelist 校验子进程环境只保留白名单变量，敏感变量被过滤，且子进程标记被追加。
func TestChildEnvWhitelist(t *testing.T) {
	// 白名单内变量应保留
	if err := os.Setenv("BAIDUPCS_GO_CONFIG_DIR", "/tmp/x2-config"); err != nil {
		t.Fatal(err)
	}
	defer os.Unsetenv("BAIDUPCS_GO_CONFIG_DIR")

	// 非白名单变量应被剔除
	if err := os.Setenv("X2_SENSITIVE_SECRET", "leak-me"); err != nil {
		t.Fatal(err)
	}
	defer os.Unsetenv("X2_SENSITIVE_SECRET")

	env := childEnv()

	has := func(name string) bool {
		for _, kv := range env {
			if strings.HasPrefix(kv, name+"=") {
				return true
			}
		}
		return false
	}

	if !has("BAIDUPCS_GO_CONFIG_DIR") {
		t.Error("白名单内的 BAIDUPCS_GO_CONFIG_DIR 未透传给子进程")
	}
	if !has("PATH") {
		t.Error("系统 PATH 未透传给子进程")
	}
	if has("X2_SENSITIVE_SECRET") {
		t.Error("非白名单敏感变量被带入子进程")
	}
	if !has("BAIDUPCS_GO_GUI_CHILD") {
		t.Error("子进程标记 BAIDUPCS_GO_GUI_CHILD 未追加")
	}
}
