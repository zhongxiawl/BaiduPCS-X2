package pcsgui

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/qjfoidnh/BaiduPCS-Go/internal/pcsconfig"
)

// 任务持久化：把任务元数据写到配置目录 gui_tasks.json，程序退出 / 崩溃后
// 重新打开仍能看到历史任务；上次未结束的任务标记为「已中断」，不自动拉起子进程。

const maxPersistedTasks = 50  // 最多保留的历史任务条数
const persistedLogsTail = 200 // 落盘日志只保留尾部 200 行

// taskRecord 落盘的任务结构（与 TaskSnapshot 对齐，去掉运行期私有字段）
type taskRecord struct {
	ID         string         `json:"id"`
	Kind       string         `json:"kind"`
	Title      string         `json:"title"`
	Detail     string         `json:"detail"`
	LocalDir   string         `json:"localDir,omitempty"`
	Args       []string       `json:"args"`
	UID        uint64         `json:"uid"`
	Status     string         `json:"status"`
	Message    string         `json:"message"`
	StartedAt  int64          `json:"startedAt"`
	EndedAt    int64          `json:"endedAt"`
	RetryCount int            `json:"retryCount"`
	Files      []FileProgress `json:"files"`
	Logs       []string       `json:"logs"`
}

// storePath 任务持久化文件路径
func (m *TaskManager) storePath() string {
	return filepath.Join(pcsconfig.GetConfigDir(), "gui_tasks.json")
}

// savetoFromArgs 从命令行参数解析 --saveto= 保存目录；旧记录未持久化 LocalDir 时兜底使用。
func savetoFromArgs(args []string) string {
	for _, a := range args {
		if v := strings.TrimPrefix(a, "--saveto="); v != a {
			return filepath.Clean(v)
		}
	}
	return ""
}

// persist 把当前任务列表原子写入磁盘（tmp + rename，避免写一半损坏）。
func (m *TaskManager) persist() {
	m.mu.Lock()
	all := make([]*Task, len(m.tasks))
	copy(all, m.tasks)
	m.mu.Unlock()

	// 超出上限只保留最新的 maxPersistedTasks 条
	start := 0
	if len(all) > maxPersistedTasks {
		start = len(all) - maxPersistedTasks
	}

	records := make([]taskRecord, 0, len(all)-start)
	for _, t := range all[start:] {
		t.mu.Lock()
		rec := taskRecord{
			ID:         t.ID,
			Kind:       t.Kind,
			Title:      t.Title,
			Detail:     t.Detail,
			LocalDir:   t.LocalDir,
			Args:       append([]string(nil), t.Args...),
			UID:        t.UID,
			Status:     t.Status,
			Message:    t.Message,
			StartedAt:  t.StartedAt.UnixMilli(),
			RetryCount: t.retryCount,
		}
		if !t.EndedAt.IsZero() {
			rec.EndedAt = t.EndedAt.UnixMilli()
		}
		for _, id := range t.FileOrder {
			if fp := t.Files[id]; fp != nil {
				cp := *fp
				rec.Files = append(rec.Files, cp)
			}
		}
		logs := t.Logs
		if len(logs) > persistedLogsTail {
			logs = logs[len(logs)-persistedLogsTail:]
		}
		rec.Logs = append([]string(nil), logs...)
		t.mu.Unlock()
		records = append(records, rec)
	}

	data, err := json.MarshalIndent(records, "", " ")
	if err != nil {
		logWarn("任务持久化序列化失败: %v", err)
		return
	}
	path := m.storePath()
	tmp := path + ".tmp"
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		logWarn("创建配置目录失败: %v", err)
		return
	}
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		logWarn("写任务临时文件失败: %v", err)
		return
	}
	if err := os.Rename(tmp, path); err != nil {
		logWarn("任务文件原子替换失败: %v", err)
	}
}

// restore 从磁盘恢复历史任务；上次运行中 / 排队中的任务标记为已中断。
func (m *TaskManager) restore() {
	data, err := os.ReadFile(m.storePath())
	if err != nil {
		return
	}
	var records []taskRecord
	if json.Unmarshal(data, &records) != nil {
		return
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	for _, rec := range records {
		t := &Task{
			ID:         rec.ID,
			Kind:       rec.Kind,
			Title:      rec.Title,
			Detail:     rec.Detail,
			LocalDir:   rec.LocalDir,
			Args:       append([]string(nil), rec.Args...),
			UID:        rec.UID,
			Files:      make(map[string]*FileProgress),
			Logs:       append([]string(nil), rec.Logs...),
			retryCount: rec.RetryCount,
			mgr:        m,
		}
		// 旧版本落盘的记录没有 localDir：下载任务从命令行 --saveto= 兜底解析，
		// 保证历史已完成下载仍能在界面上打开本地保存目录。
		if t.LocalDir == "" && t.Kind == "download" {
			t.LocalDir = savetoFromArgs(t.Args)
		}
		if rec.StartedAt > 0 {
			t.StartedAt = time.UnixMilli(rec.StartedAt)
		} else {
			t.StartedAt = time.Now()
		}
		if rec.EndedAt > 0 {
			t.EndedAt = time.UnixMilli(rec.EndedAt)
		}
		switch rec.Status {
		case StatusDone, StatusFailed, StatusCanceled:
			t.Status = rec.Status
			t.Message = rec.Message
		default:
			// 上次未结束：中断态，不自动拉起子进程
			t.Status = StatusInterrupted
			t.Message = "程序退出时任务中断，可重新发起下载 / 上传"
		}
		for i := range rec.Files {
			fp := rec.Files[i]
			cp := fp
			t.Files[cp.ID] = &cp
			t.FileOrder = append(t.FileOrder, cp.ID)
		}
		m.tasks = append(m.tasks, t)
	}

	// 序号接续，避免恢复后新任务 ID 与历史冲突
	for _, t := range m.tasks {
		if v, err := strconv.Atoi(t.ID); err == nil && v > m.seq {
			m.seq = v
		}
	}
}
