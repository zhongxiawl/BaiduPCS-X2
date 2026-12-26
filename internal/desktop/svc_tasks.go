package desktop

// 统一后台任务中心骨架：上传 / 下载 / 转存等大文件操作进队列，
// 由执行器驱动进度、状态与事件推送。
//
// 本批次先落地「任务模型 + 内存管理器 + 查询/取消/清理 + 事件推送」，
// 并发槽位与真实执行器（分片下载、断点续传、进度回调）随后续批次接入。
// 与旧版 pcsgui 子进程泵 + stdout 解析模型不同：新内核执行器跑在进程内，
// 进度由回调直接更新任务字段，不再解析中文终端表格。

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"
)

// 任务状态常量
const (
	taskPending  = "pending"  // 已入队，等待执行槽
	taskRunning  = "running"  // 正在传输
	taskDone     = "done"     // 成功
	taskFailed   = "failed"   // 失败
	taskCanceled = "canceled" // 已取消
)

// Task 一个后台传输任务。
type Task struct {
	mu      sync.Mutex
	ID      string  `json:"id"`
	Kind    string  `json:"kind"` // download / upload / transfer
	Title   string  `json:"title"`
	Detail  string  `json:"detail"`
	Status  string  `json:"status"`
	Message string  `json:"message"`
	Percent float64 `json:"percent"`
	// DoneBytes / TotalBytes 为本任务累计字节；前端展示文案由前端按大小格式化。
	DoneBytes  int64    `json:"doneBytes"`
	TotalBytes int64    `json:"totalBytes"`
	StartedAt  int64    `json:"startedAt"` // 毫秒时间戳
	EndedAt    int64    `json:"endedAt"`
	Logs       []string `json:"logs"`
	canceled   bool
}

// Snapshot 导出对外 JSON 快照（拷贝字段，避免前端拿到内部锁状态）。
func (t *Task) Snapshot() TaskSnapshot {
	t.mu.Lock()
	defer t.mu.Unlock()
	logs := make([]string, len(t.Logs))
	copy(logs, t.Logs)
	return TaskSnapshot{
		ID: t.ID, Kind: t.Kind, Title: t.Title, Detail: t.Detail,
		Status: t.Status, Message: t.Message, Percent: t.Percent,
		DoneBytes: t.DoneBytes, TotalBytes: t.TotalBytes,
		StartedAt: t.StartedAt, EndedAt: t.EndedAt, Logs: logs,
	}
}

// TaskSnapshot 任务对外快照。
type TaskSnapshot struct {
	ID         string   `json:"id"`
	Kind       string   `json:"kind"`
	Title      string   `json:"title"`
	Detail     string   `json:"detail"`
	Status     string   `json:"status"`
	Message    string   `json:"message"`
	Percent    float64  `json:"percent"`
	DoneBytes  int64    `json:"doneBytes"`
	TotalBytes int64    `json:"totalBytes"`
	StartedAt  int64    `json:"startedAt"`
	EndedAt    int64    `json:"endedAt"`
	Logs       []string `json:"logs"`
}

// TaskManager 管理全部后台任务，并发安全。
type TaskManager struct {
	mu    sync.Mutex
	tasks []*Task
	seq   int64
}

// 全局任务管理器（与桥一样，进程内唯一）。
var taskMgr = NewTaskManager()

// NewTaskManager 创建空管理器。
func NewTaskManager() *TaskManager { return &TaskManager{} }

// Add 入队一个新任务；状态为 pending。执行器接入后由调度器拉起。
func (m *TaskManager) Add(kind, title, detail string) *Task {
	m.mu.Lock()
	m.seq++
	id := fmt.Sprintf("t-%d", m.seq)
	t := &Task{
		ID: id, Kind: kind, Title: title, Detail: detail,
		Status: taskPending, StartedAt: time.Now().UnixMilli(),
	}
	m.tasks = append(m.tasks, t)
	m.mu.Unlock()
	m.publish(t)
	return t
}

// get 按 ID 取任务（调用方不持锁）。
func (m *TaskManager) get(id string) *Task {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, t := range m.tasks {
		if t.ID == id {
			return t
		}
	}
	return nil
}

// Cancel 取消任务；已结束的任务不再改动。
func (m *TaskManager) Cancel(id string) error {
	t := m.get(id)
	if t == nil {
		return errors.New("任务不存在")
	}
	t.mu.Lock()
	switch t.Status {
	case taskDone, taskFailed, taskCanceled:
		t.mu.Unlock()
		return nil
	}
	t.canceled = true
	t.Status = taskCanceled
	t.EndedAt = time.Now().UnixMilli()
	t.Message = "已取消"
	t.mu.Unlock()
	m.publish(t)
	return nil
}

// Remove 从列表移除任务（不取消进行中的任务，移除前应先 Cancel）。
func (m *TaskManager) Remove(id string) error {
	m.mu.Lock()
	for i, t := range m.tasks {
		if t.ID == id {
			m.tasks = append(m.tasks[:i], m.tasks[i+1:]...)
			m.mu.Unlock()
			return nil
		}
	}
	m.mu.Unlock()
	return errors.New("任务不存在")
}

// ClearFinished 移除所有已结束（成功/失败/取消）的任务，返回清理条数。
func (m *TaskManager) ClearFinished() int {
	m.mu.Lock()
	kept := m.tasks[:0]
	removed := 0
	for _, t := range m.tasks {
		t.mu.Lock()
		done := t.Status == taskDone || t.Status == taskFailed || t.Status == taskCanceled
		t.mu.Unlock()
		if done {
			removed++
		} else {
			kept = append(kept, t)
		}
	}
	m.tasks = kept
	m.mu.Unlock()
	return removed
}

// Snapshots 返回全部任务快照（按入队顺序）。
func (m *TaskManager) Snapshots() []TaskSnapshot {
	m.mu.Lock()
	out := make([]TaskSnapshot, len(m.tasks))
	for i, t := range m.tasks {
		out[i] = t.Snapshot()
	}
	m.mu.Unlock()
	return out
}

// Stats 汇总进行中 / 等待 / 完成 / 失败数量。
func (m *TaskManager) Stats() map[string]any {
	m.mu.Lock()
	st := map[string]int{"pending": 0, "running": 0, "done": 0, "failed": 0, "canceled": 0}
	for _, t := range m.tasks {
		st[t.Status]++
	}
	n := len(m.tasks)
	m.mu.Unlock()
	return map[string]any{"total": n, "byStatus": st}
}

// publish 把任务快照推给前端；poster 未注入时 Emit 内部静默丢弃。
func (m *TaskManager) publish(t *Task) {
	GetBridge().Emit("task.update", t.Snapshot())
}

// ---- 桥方法 ----

type idParams struct {
	ID string `json:"id"`
}

// taskList 任务列表。
func taskList(_ context.Context, _ json.RawMessage) (any, error) {
	return map[string]any{"tasks": taskMgr.Snapshots()}, nil
}

// taskStats 任务汇总。
func taskStats(_ context.Context, _ json.RawMessage) (any, error) {
	return taskMgr.Stats(), nil
}

// taskCancel 取消指定任务。
func taskCancel(_ context.Context, raw json.RawMessage) (any, error) {
	p, err := Params[idParams](raw)
	if err != nil {
		return nil, err
	}
	if err := taskMgr.Cancel(p.ID); err != nil {
		return nil, err
	}
	return map[string]any{"id": p.ID}, nil
}

// taskRemove 从列表移除指定任务。
func taskRemove(_ context.Context, raw json.RawMessage) (any, error) {
	p, err := Params[idParams](raw)
	if err != nil {
		return nil, err
	}
	if err := taskMgr.Remove(p.ID); err != nil {
		return nil, err
	}
	return map[string]any{"id": p.ID}, nil
}

// taskClear 清理所有已结束任务。
func taskClear(_ context.Context, _ json.RawMessage) (any, error) {
	return map[string]any{"removed": taskMgr.ClearFinished()}, nil
}
