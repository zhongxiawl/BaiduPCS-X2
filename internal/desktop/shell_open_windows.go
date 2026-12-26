//go:build windows

package desktop

// 在 Windows 资源管理器中打开本地目录。

import (
	"fmt"
	"os"
	"os/exec"
)

// openLocalFolder 校验目录存在后，用 explorer.exe 打开。
// explorer.exe 即使成功也常返回非 0 退出码，因此只在 Start 阶段报错，
// 不在 Wait 返回值上判失败；子进程交后台回收，不阻塞桥调用。
func openLocalFolder(dir string) error {
	if st, err := os.Stat(dir); err != nil || !st.IsDir() {
		return fmt.Errorf("目录不存在: %s", dir)
	}
	cmd := exec.Command("explorer.exe", dir)
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	return nil
}
