package desktop

// 统一后台任务中心骨架：上传 / 下载 / 转存等大文件操作进队列，
// 由执行器驱动进度、状态与事件推送。
//
// 本批次先落地「任务模型 + 内存管理器 + 查询/取消/清理 + 事件推送」，
// 并发槽位与真实执行器（分片下载、断点续传、进度回调）随后续批次接入。
// 与旧版 pcsgui 子进程泵 + stdout 解析模型不同：新内核执行器跑在进程内，
// 进度由回调直接更新任务字段，不再解析中文终端表格。

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/qjfoidnh/BaiduPCS-Go/internal/pcsconfig"
)

// 任务状态常量
const (
	taskPending     = "pending"     // 已入队，等待执行槽
	taskRunning     = "running"     // 正在传输
	taskDone        = "done"        // 成功
	taskFailed      = "failed"      // 失败
	taskCanceled    = "canceled"    // 已取消
	taskInterrupted = "interrupted" // 上次运行中断：旧进程退出，子进程未复活，仅留历史
)

// terminalStatus 判断是否为终态（不再继续推进）。
func terminalStatus(s string) bool {
	return s == taskDone || s == taskFailed || s == taskCanceled || s == taskInterrupted
}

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
	LocalDir   string   `json:"localDir,omitempty"` // 下载任务本地保存目录，供「打开目录」使用
	Logs       []string `json:"logs"`
	canceled   bool
	cmd        *exec.Cmd
	args       []string
}

// logMaxLines 任务日志上限，防止长时间传输把内存撑爆。
const logMaxLines = 500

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
		StartedAt: t.StartedAt, EndedAt: t.EndedAt, LocalDir: t.LocalDir, Logs: logs,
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
	LocalDir   string   `json:"localDir,omitempty"`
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

// AddExec 入队一个带子进程命令的传输任务，并立即拉起执行。
// 本轮不做并发槽位调度：直接启动；槽位池 / 限速 / 自动重试随后续批次接入。
func (m *TaskManager) AddExec(kind, title, detail, localDir string, args []string) *Task {
	m.mu.Lock()
	m.seq++
	id := fmt.Sprintf("t-%d", m.seq)
	t := &Task{
		ID: id, Kind: kind, Title: title, Detail: detail, LocalDir: localDir,
		args:      append([]string(nil), args...),
		Status:    taskPending,
		StartedAt: time.Now().UnixMilli(),
	}
	m.tasks = append(m.tasks, t)
	m.mu.Unlock()
	m.publish(t)
	go m.startChild(t)
	return t
}

// startChild 启动子进程并等待结束（独立 goroutine）。
func (m *TaskManager) startChild(t *Task) {
	cmd, err := newChildCmd(t.args)
	if err != nil {
		t.finish(taskFailed, "启动子进程失败: "+err.Error())
		return
	}
	pr, pw, err := os.Pipe()
	if err != nil {
		t.finish(taskFailed, "日志管道创建失败: "+err.Error())
		return
	}
	cmd.Stdout = pw
	cmd.Stderr = pw

	t.mu.Lock()
	t.cmd = cmd
	t.Status = taskRunning
	t.mu.Unlock()
	_ = pw.Close() // 父进程关写端，子进程退出后读端才会 EOF
	m.publish(t)

	readDone := scanTaskLogs(t, pr)

	waitErr := cmd.Wait()
	// 等日志归集收尾（最多 2s），避免漏掉结尾的错误行。
	select {
	case <-readDone:
	case <-time.After(2 * time.Second):
	}

	exitCode := 0
	if waitErr != nil {
		if ee, ok := waitErr.(*exec.ExitError); ok {
			exitCode = ee.ExitCode()
		} else {
			exitCode = -1
		}
	}

	t.mu.Lock()
	canceled := t.canceled
	kind := t.Kind
	logs := append([]string(nil), t.Logs...)
	t.mu.Unlock()

	switch {
	case canceled:
		t.finish(taskCanceled, "已手动取消")
	case exitCode != 0:
		if m := detectFailure(logs); m != "" {
			t.finish(taskFailed, m)
		} else {
			t.finish(taskFailed, fmt.Sprintf("进程异常退出（退出码 %d）", exitCode))
		}
	case detectFailure(logs) != "":
		// 原版不少命令失败时只打印错误、退出码仍为 0，按输出特征兜底判失败。
		t.finish(taskFailed, detectFailure(logs))
	default:
		msg := "执行完成"
		// 空传输兜底：目标不存在或登录失效时，download/upload 常只输出 0B 空结果且退出码为 0。
		if kind == "download" || kind == "upload" {
			joined := strings.Join(logs, "\n")
			if strings.Contains(joined, "0B") || strings.Contains(joined, "0 B") {
				t.finish(taskFailed, "未传输任何文件：目标路径可能不存在，或登录状态已失效（可展开日志查看）")
				return
			}
		}
		t.finish(taskDone, msg)
	}
}

// scanTaskLogs 逐行归集子进程输出到任务日志；返回的通道在日志读完后关闭。
func scanTaskLogs(t *Task, pr *os.File) <-chan struct{} {
	done := make(chan struct{})
	go func() {
		defer close(done)
		sc := bufio.NewScanner(pr)
		for sc.Scan() {
			t.appendLog(strings.TrimSpace(sc.Text()))
		}
		_ = pr.Close()
	}()
	return done
}

// failureMarkers 原版 CLI 常见的失败输出特征。
var failureMarkers = []string{
	"以下文件下载失败", "以下文件上传失败", "未登录", "请先登录", "未设置任何百度帐号",
	"链接格式非法", "链接地址或提取码非法", "秒传已不再被支持", "失败: ", "失败：", "错误: ", "错误：",
	"user is not authorized", "panic:", "no such file", "cannot find",
}

// detectFailure 从日志尾部倒查失败特征，命中返回该行；未命中返回空串。
func detectFailure(logs []string) string {
	for i := len(logs) - 1; i >= 0; i-- {
		l := logs[i]
		if l == "" || strings.HasPrefix(l, "[0] 提示") {
			continue
		}
		// 正常流程里带"失败"但不算失败的行（重试 / 跳过秒传等）。
		if strings.Contains(l, "跳过秒传失败") || strings.Contains(l, "重试") || strings.Contains(l, "秒传失败, 开始") {
			continue
		}
		for _, mk := range failureMarkers {
			if strings.Contains(l, mk) {
				return l
			}
		}
	}
	return ""
}

// appendLog 追加一行日志，超过上限时丢最旧的一行。
func (t *Task) appendLog(line string) {
	if line == "" {
		return
	}
	t.mu.Lock()
	if len(t.Logs) >= logMaxLines {
		t.Logs = t.Logs[1:]
	}
	t.Logs = append(t.Logs, line)
	t.mu.Unlock()
}

// finish 统一收尾：置终态、记结束时间并推送快照。
func (t *Task) finish(status, msg string) {
	t.mu.Lock()
	t.Status = status
	t.Message = msg
	t.EndedAt = time.Now().UnixMilli()
	t.mu.Unlock()
	taskMgr.publish(t)
	taskMgr.Persist() // 终态落盘，便于下次启动看到历史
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
	cmd := t.cmd
	t.mu.Unlock()
	if cmd != nil && cmd.Process != nil {
		_ = cmd.Process.Kill()
	}
	// 子进程由 waitLoop 收尾；cmd 为 nil（尚未拉起）时直接置终态。
	if cmd == nil {
		t.mu.Lock()
		t.Status = taskCanceled
		t.EndedAt = time.Now().UnixMilli()
		t.Message = "已取消"
		t.mu.Unlock()
		m.publish(t)
	}
	return nil
}

// Remove 从列表移除任务（不取消进行中的任务，移除前应先 Cancel）。
func (m *TaskManager) Remove(id string) error {
	m.mu.Lock()
	for i, t := range m.tasks {
		if t.ID == id {
			m.tasks = append(m.tasks[:i], m.tasks[i+1:]...)
			m.mu.Unlock()
			m.Persist()
			return nil
		}
	}
	m.mu.Unlock()
	return errors.New("任务不存在")
}

// ClearFinished 移除所有已结束（成功/失败/取消/中断）的任务，返回清理条数。
func (m *TaskManager) ClearFinished() int {
	m.mu.Lock()
	kept := m.tasks[:0]
	removed := 0
	for _, t := range m.tasks {
		t.mu.Lock()
		done := terminalStatus(t.Status)
		t.mu.Unlock()
		if done {
			removed++
		} else {
			kept = append(kept, t)
		}
	}
	m.tasks = kept
	m.mu.Unlock()
	if removed > 0 {
		m.Persist()
	}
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

// Stats 汇总进行中 / 等待 / 完成 / 失败 / 中断数量。
func (m *TaskManager) Stats() map[string]any {
	m.mu.Lock()
	st := map[string]int{"pending": 0, "running": 0, "done": 0, "failed": 0, "canceled": 0, "interrupted": 0}
	for _, t := range m.tasks {
		st[t.Status]++
	}
	n := len(m.tasks)
	m.mu.Unlock()
	return map[string]any{"total": n, "byStatus": st}
}

// Persist 把当前任务快照原子落盘（锁内拷贝快照，锁外写盘，避免持锁做 IO）。
// 落盘失败不影响运行：只留历史记录，失败静默忽略，下一次状态变化再写。
func (m *TaskManager) Persist() {
	snaps := m.Snapshots()
	if len(snaps) > taskHistoryMax {
		snaps = snaps[len(snaps)-taskHistoryMax:]
	}
	_ = writeJSONAtomic(taskHistoryFile, snaps)
}

// LoadHistory 启动时从 tasks.json 恢复上次运行的历史任务。
// 旧进程里 pending/running 的子进程已随旧进程退出，不能复活，统一标记为 interrupted；
// 终态任务原样保留。文件不存在（首次运行）或损坏时静默继续，不阻塞启动。
func (m *TaskManager) LoadHistory() {
	var snaps []TaskSnapshot
	if err := readJSONFile(taskHistoryFile, &snaps); err != nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	maxSeq := m.seq
	for _, s := range snaps {
		t := &Task{
			ID:         s.ID,
			Kind:       s.Kind,
			Title:      s.Title,
			Detail:     s.Detail,
			Status:     s.Status,
			Message:    s.Message,
			Percent:    s.Percent,
			DoneBytes:  s.DoneBytes,
			TotalBytes: s.TotalBytes,
			StartedAt:  s.StartedAt,
			EndedAt:    s.EndedAt,
			LocalDir:   s.LocalDir,
			Logs:       append([]string(nil), s.Logs...),
		}
		// 旧进程里尚未结束的任务无法复活，仅留作历史。
		if t.Status == taskPending || t.Status == taskRunning {
			t.Status = taskInterrupted
			t.Message = "上次运行中断（进程退出），未自动恢复"
			if t.EndedAt == 0 {
				t.EndedAt = time.Now().UnixMilli()
			}
		}
		m.tasks = append(m.tasks, t)
		// 跟随历史任务编号推进 seq，避免新任务 ID 与历史冲突。
		if n := parseTaskSeq(t.ID); n > maxSeq {
			maxSeq = n
		}
	}
	m.seq = maxSeq
}

// parseTaskSeq 从任务 ID（形如 t-12）解析编号；解析不出返回 0。
func parseTaskSeq(id string) int64 {
	var n int64
	if _, err := fmt.Sscanf(id, "t-%d", &n); err != nil {
		return 0
	}
	return n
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

// ---- 传输执行器桥方法（子进程跑本程序 CLI 子命令）----

type downloadParams struct {
	Paths  []string `json:"paths"`
	SaveTo string   `json:"saveTo"`
}

// taskDownload 加入下载任务；保存目录未指定时回退全局下载目录。
func taskDownload(_ context.Context, raw json.RawMessage) (any, error) {
	p, err := Params[downloadParams](raw)
	if err != nil {
		return nil, err
	}
	if len(p.Paths) == 0 {
		return nil, errors.New("请选择要下载的文件或文件夹")
	}
	paths := make([]string, 0, len(p.Paths))
	for _, x := range p.Paths {
		c := cleanRemotePath(x)
		if c == "/" {
			return nil, errors.New("不能直接下载根目录，请进入具体文件夹后选择")
		}
		paths = append(paths, c)
	}
	if _, err := requireLogin(); err != nil {
		return nil, err
	}
	saveTo := strings.TrimSpace(p.SaveTo)
	if saveTo == "" {
		saveTo = pcsconfig.Config.SaveDir
	}
	args := []string{"download"}
	args = append(args, paths...)
	if saveTo != "" {
		args = append(args, "--saveto="+filepath.Clean(saveTo))
	}
	title := "下载 " + path.Base(paths[0])
	detail := paths[0]
	if len(paths) > 1 {
		detail = fmt.Sprintf("%s 等 %d 项", paths[0], len(paths))
	}
	t := taskMgr.AddExec("download", title, detail, saveTo, args)
	return map[string]any{"id": t.ID}, nil
}

type uploadParams struct {
	LocalPaths []string `json:"localPaths"`
	TargetDir  string   `json:"targetDir"`
}

// taskUpload 加入上传任务。本地绝对路径由调用方传入（WebView2 系统文件选择器后续接入）。
func taskUpload(_ context.Context, raw json.RawMessage) (any, error) {
	p, err := Params[uploadParams](raw)
	if err != nil {
		return nil, err
	}
	local := make([]string, 0, len(p.LocalPaths))
	for _, x := range p.LocalPaths {
		if x = strings.TrimSpace(x); x != "" {
			local = append(local, x)
		}
	}
	if len(local) == 0 {
		return nil, errors.New("请选择要上传的本地文件或文件夹")
	}
	if _, err := requireLogin(); err != nil {
		return nil, err
	}
	target := cleanRemotePath(p.TargetDir)
	args := []string{"upload", "--norapid"} // 秒传通道已失效，直接普通分片上传，跳过秒传探测
	args = append(args, local...)
	args = append(args, target)
	title := "上传 " + path.Base(local[0])
	detail := local[0] + " → " + target
	t := taskMgr.AddExec("upload", title, detail, "", args)
	return map[string]any{"id": t.ID}, nil
}
