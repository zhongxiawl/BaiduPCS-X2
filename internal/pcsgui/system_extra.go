package pcsgui

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"time"

	"github.com/qjfoidnh/BaiduPCS-Go/internal/pcsconfig"
)

// 本文件承载 P2 批次新增的系统级接口：
//   - /api/stats          任务与流量汇总（F-3 数据源）
//   - /api/config/export  导出配置 + 任务历史（F-8）
//   - /api/config/import  导入配置 + 任务历史（落盘后需重启生效，避免在内存里半载配置）
//   - /api/cleanup/list   列出本地残留暂存文件（F-6）
//   - /api/cleanup/remove 删除指定残留文件（路径限定在配置目录内，防止越界删除）

// apiStats 返回任务状态汇总与累计传输字节
func (s *Server) apiStats(w http.ResponseWriter, _ *http.Request) {
	ok(w, s.tasks.Stats())
}

// exportBundle 导出包结构
type exportBundle struct {
	ExportedAt int64           `json:"exportedAt"`
	Config     json.RawMessage `json:"config"`
	Tasks      json.RawMessage `json:"tasks"`
}

// apiConfigExport 读取配置文件与任务历史，打包为一个 JSON 供下载
func (s *Server) apiConfigExport(w http.ResponseWriter, _ *http.Request) {
	cfgPath := filepath.Join(pcsconfig.GetConfigDir(), pcsconfig.ConfigName)
	taskPath := s.tasks.storePath()

	cfgRaw, err := os.ReadFile(cfgPath)
	if err != nil {
		cfgRaw = json.RawMessage("{}")
	}
	taskRaw, err := os.ReadFile(taskPath)
	if err != nil {
		taskRaw = json.RawMessage("[]")
	}
	bundle := exportBundle{
		ExportedAt: time.Now().UnixMilli(),
		Config:     cfgRaw,
		Tasks:      taskRaw,
	}
	ok(w, bundle)
}

// apiConfigImport 写入配置与任务历史；落盘后需重启程序才能在内存里完整重载。
func (s *Server) apiConfigImport(w http.ResponseWriter, r *http.Request) {
	var bundle exportBundle
	if err := decodeBody(r, &bundle); err != nil {
		fail(w, err)
		return
	}
	if len(bundle.Config) == 0 {
		bundle.Config = json.RawMessage("{}")
	}
	if len(bundle.Tasks) == 0 {
		bundle.Tasks = json.RawMessage("[]")
	}
	// 校验 JSON 合法性后再落盘，避免写入损坏配置
	if !json.Valid(bundle.Config) || !json.Valid(bundle.Tasks) {
		fail(w, errors.New("导入内容不是合法的 JSON"))
		return
	}
	if err := writeAtomic(filepath.Join(pcsconfig.GetConfigDir(), pcsconfig.ConfigName), bundle.Config, 0o600); err != nil {
		fail(w, err)
		return
	}
	if err := writeAtomic(s.tasks.storePath(), bundle.Tasks, 0o600); err != nil {
		fail(w, err)
		return
	}
	logInfo("配置与任务历史已导入，重启程序后生效")
	ok(w, map[string]any{"restartRequired": true})
}

// writeAtomic 原子写文件：先写 tmp 再 rename，避免写一半损坏
func writeAtomic(path string, data []byte, perm os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, perm); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// stageDir 拖拽上传暂存目录（F-6 清理范围）
func stageDir() string {
	return filepath.Join(pcsconfig.GetConfigDir(), "gui_stage")
}

// cleanupItem 残留文件条目
type cleanupItem struct {
	Path string `json:"path"`
	Name string `json:"name"`
	Size int64  `json:"size"`
}

// apiCleanupList 列出暂存目录下的残留文件与总大小（不递归子目录之外）
func (s *Server) apiCleanupList(w http.ResponseWriter, _ *http.Request) {
	items, total, err := scanStage(stageDir())
	if err != nil {
		fail(w, err)
		return
	}
	ok(w, map[string]any{"items": items, "totalSize": total})
}

// scanStage 扫描目录下的文件条目（含子目录内文件），返回条目与总字节
func scanStage(dir string) ([]cleanupItem, int64, error) {
	items := make([]cleanupItem, 0)
	var total int64
	root, err := os.Open(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return items, 0, nil
		}
		return items, 0, err
	}
	defer root.Close()

	entries, err := root.ReadDir(-1)
	if err != nil {
		return items, 0, err
	}
	for _, e := range entries {
		full := filepath.Join(dir, e.Name())
		if e.IsDir() {
			sub, subTotal, err := scanStage(full)
			if err != nil {
				continue
			}
			items = append(items, sub...)
			total += subTotal
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		items = append(items, cleanupItem{Path: full, Name: e.Name(), Size: info.Size()})
		total += info.Size()
	}
	sort.Slice(items, func(i, j int) bool { return items[i].Path < items[j].Path })
	return items, total, nil
}

// apiCleanupRemove 删除指定残留文件；路径必须位于配置目录内，防止越界删除。
func (s *Server) apiCleanupRemove(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Paths []string `json:"paths"`
		All   bool     `json:"all"`
	}
	if err := decodeBody(r, &req); err != nil {
		fail(w, err)
		return
	}
	root, err := filepath.Abs(pcsconfig.GetConfigDir())
	if err != nil {
		fail(w, err)
		return
	}
	removed := 0
	if req.All {
		if err := os.RemoveAll(stageDir()); err != nil {
			logWarn("清理暂存目录失败: %v", err)
		} else {
			removed++
		}
	} else {
		for _, p := range req.Paths {
			abs, err := filepath.Abs(p)
			if err != nil {
				continue
			}
			rel, err := filepath.Rel(root, abs)
			if err != nil || rel == ".." || rel == "." || filepath.IsAbs(rel) {
				continue // 越界路径拒绝删除
			}
			if err := os.Remove(abs); err != nil {
				logWarn("删除残留文件失败 %s: %v", abs, err)
			} else {
				removed++
			}
		}
	}
	ok(w, map[string]any{"removed": removed})
}
