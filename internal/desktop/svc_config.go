package desktop

// 本地持久化基础设施（P4）。
//
// 背景：桌面单机版不监听对外端口、也不连数据库；任务历史、界面偏好等运行时数据
// 都落在本机配置目录下的 JSON 文件里。这里只提供与业务无关的两个底层能力：
//
//  1. 配置目录定位（优先启动时注入的 meta.ConfigDir，逐级回退到上游配置目录 / 启动目录）；
//  2. JSON 的原子读写——写盘先落临时文件 + fsync + rename，避免写到一半断电 / 崩溃留下
//     半截 JSON，下次启动读到损坏文件。
//
// 本文件不做任何业务规则，也不自带锁：调用方负责在合适的临界区内把数据准备好，
// 这里只保证"落盘动作本身是原子的"。

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/qjfoidnh/BaiduPCS-Go/internal/pcsconfig"
)

// desktopDataDir 返回运行时数据所在目录（配置目录）。
// 优先级：启动时注入的 meta.ConfigDir > 上游 pcsconfig 配置目录 > 启动兜底目录。
func desktopDataDir() string {
	if meta.ConfigDir != "" {
		return meta.ConfigDir
	}
	if d := pcsconfig.GetConfigDir(); d != "" {
		return d
	}
	return BootDir()
}

// dataFilePath 把相对文件名拼到数据目录下。
func dataFilePath(name string) string {
	return filepath.Join(desktopDataDir(), name)
}

// readJSONFile 读取数据目录下的 JSON 文件并解码到 v。
// 文件不存在时返回 fs.ErrNotExist，调用方据此区分"首次运行"与"文件损坏"；
// 文件存在但解码失败返回原始 JSON 错误，由调用方决定是否重置。
func readJSONFile(name string, v any) error {
	path := dataFilePath(name)
	raw, err := os.ReadFile(path)
	if err != nil {
		// os.IsNotExist 覆盖不存在 / 目录缺失等情形，统一返回 fs.ErrNotExist 便于判断。
		if errors.Is(err, fs.ErrNotExist) {
			return fs.ErrNotExist
		}
		return err
	}
	if len(raw) == 0 {
		return fs.ErrNotExist
	}
	if err := json.Unmarshal(raw, v); err != nil {
		return fmt.Errorf("解析 %s 失败: %w", path, err)
	}
	return nil
}

// writeJSONAtomic 把 v 以 JSON 原子写入数据目录下的 name 文件。
// 流程：确保目录存在 → 同目录写临时文件 → fsync 落盘 → rename 替换目标文件。
// rename 在同目录内是原子操作；中途失败会清理临时文件，不会留下半截目标文件。
func writeJSONAtomic(name string, v any) error {
	path := dataFilePath(name)
	if dir := filepath.Dir(path); dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return fmt.Errorf("创建配置目录失败: %w", err)
		}
	}

	raw, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return fmt.Errorf("序列化数据失败: %w", err)
	}

	// 同目录临时文件：rename 必须和目标在同一文件系统，不能放 /tmp。
	tmp, err := os.CreateTemp(filepath.Dir(path), filepath.Base(name)+".tmp.*")
	if err != nil {
		return fmt.Errorf("创建临时文件失败: %w", err)
	}
	tmpName := tmp.Name()
	defer func() {
		// 正常路径下 rename 后临时文件已不存在；这里兜底清理任何残留。
		_ = os.Remove(tmpName)
	}()

	if _, err := tmp.Write(raw); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("写临时文件失败: %w", err)
	}
	if err := tmp.Sync(); err != nil { // 先把内容刷到磁盘再 rename
		_ = tmp.Close()
		return fmt.Errorf("刷盘失败: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("关闭临时文件失败: %w", err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		return fmt.Errorf("替换目标文件失败: %w", err)
	}
	return nil
}

// taskHistoryFile 任务历史落盘文件名（放在配置目录下）。
const taskHistoryFile = "tasks.json"

// 历史任务最多保留的条数：只留最近 N 条，避免长时间使用后 tasks.json 无限膨胀。
const taskHistoryMax = 200
