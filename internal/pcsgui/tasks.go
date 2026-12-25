package pcsgui

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/qjfoidnh/BaiduPCS-Go/internal/pcsconfig"
)

// 任务状态
const (
	StatusRunning     = "running"
	StatusDone        = "done"
	StatusFailed      = "failed"
	StatusCanceled    = "canceled"
	StatusPending     = "pending"     // 排队中，等待并发名额
	StatusInterrupted = "interrupted" // 上次程序退出时未结束，恢复后保留为中断态
)

const maxTaskLogs = 800

// stallTimeout 运行中任务超过该时长无任何输出，标记为疑似卡死（只读标记，不自动强杀）
const stallTimeout = 120 * time.Second

// childEnvAllow 子进程环境变量白名单。
// 子进程只透传系统运行所必需的变量与本程序自身约定变量，不再全量继承 os.Environ()，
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

// childEnv 按白名单过滤当前环境，生成子进程环境变量；末尾追加子进程标记。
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
	out = append(out, "BAIDUPCS_GO_GUI_CHILD=1")
	return out
}

// FileProgress 单个文件的进度（解析自原版 CLI 的进度输出）
type FileProgress struct {
	ID         string  `json:"id"`
	Name       string  `json:"name"`
	Done       string  `json:"done"`    // 已传输大小文本，如 12.34MB
	Total      string  `json:"total"`   // 总大小文本
	Speed      string  `json:"speed"`   // 速度文本，如 1.23MB/s
	Left       string  `json:"left"`    // 剩余时间文本
	Percent    float64 `json:"percent"` // 0-100
	State      string  `json:"state"`   // pending / running / done / skipped / failed
	Note       string  `json:"note,omitempty"`
	DoneBytes  int64   `json:"-"`
	TotalBytes int64   `json:"-"`
}

// TaskSnapshot 任务的对外 JSON 快照
type TaskSnapshot struct {
	ID         string         `json:"id"`
	Kind       string         `json:"kind"` // download / upload / transfer
	Title      string         `json:"title"`
	Detail     string         `json:"detail"`
	LocalDir   string         `json:"localDir,omitempty"` // 下载任务的本地保存目录，供「打开目录」使用
	Status     string         `json:"status"`
	Message    string         `json:"message"`
	Command    string         `json:"command"`
	UID        uint64         `json:"uid"`
	StartedAt  int64          `json:"startedAt"` // 毫秒时间戳
	EndedAt    int64          `json:"endedAt"`
	Elapsed    float64        `json:"elapsed"` // 秒
	Percent    float64        `json:"percent"`
	RetryCount int            `json:"retryCount"` // 已自动重试次数
	Stalled    bool           `json:"stalled"`    // 运行中长时间无输出（疑似卡死）
	DoneBytes  int64          `json:"doneBytes"`  // 本任务已传输字节累计
	Logs       []string       `json:"logs"`
	Files      []FileProgress `json:"files"`
}

// Task 一个后台传输任务（对应一个隐藏的本程序自身子进程，跑上游 CLI 命令）
type Task struct {
	mu        sync.Mutex
	mgr       *TaskManager
	ID        string
	Kind      string
	Title     string
	Detail    string
	LocalDir  string // 下载任务本地保存目录（上传/转存为空）
	Args      []string
	UID       uint64 // 发起任务的账号 UID，用于多账号归属过滤
	Status    string
	Message   string
	StartedAt time.Time
	EndedAt   time.Time
	Logs      []string
	Files     map[string]*FileProgress
	FileOrder []string
	cmd       *exec.Cmd
	readDone  chan struct{} // readLoop 读完管道后关闭，保证退出判定时日志已收全
	canceled  bool

	retryCount int       // 已自动重试次数
	lastActive time.Time // 最近一次收到子进程输出的时间（卡死判定用）

	// ---- 进程内任务（v4.5 转存改造）----
	// run 非空时本任务不 fork 子进程，直接在当前进程执行该函数。
	// 这样转存省掉了进程冷启动、配置重读与 TLS 重建；Args 仍保存可读参数，
	// 供持久化 / 任务详情展示 / 失败重试时重建（见 parseTransferArgs）。
	run       func(*Task) error
	ctx       context.Context
	cancelRun context.CancelFunc
}

// TaskManager 管理全部任务
type TaskManager struct {
	mu      sync.Mutex
	tasks   []*Task
	seq     int
	exePath string
	bus     *eventBus // SSE 事件总线（P1-1），状态变更时发布 task 事件

	// version 单调递增版本戳（P1-5）：任何任务字段变更 +1，前端只比版本号，
	// 不再每轮全量 JSON.stringify 文件明细做签名 diff。
	version atomic.Int64

	// transferExec 转存任务的进程内执行器，由 Server 在启动时注入；
	// 为 nil 时（如单元测试）转存任务退回 fork 子进程的老路径。
	transferExec func(t *Task, spec transferSpec) error

	// capFn 各类任务的并发上限取值函数，由 Server 注入「读配置只读快照」实现；
	// 为 nil 时退回 kindCap（直接读上游全局配置，仅测试/无 Server 场景使用）。
	capFn func(kind string) int

	// retryFn 自动重试次数取值函数，同样由 Server 注入快照读取实现。
	retryFn func() int

	// 持久化防抖（P0-3）：状态变更只置脏，1s 内合并落盘一次；退出时强制同步落盘。
	persistTimer *time.Timer
	persistDirty bool
}

func NewTaskManager(exePath string) *TaskManager {
	return &TaskManager{exePath: exePath}
}

// setBus 绑定 SSE 事件总线；未绑定（如单测）时不发事件。
func (m *TaskManager) setBus(b *eventBus) { m.bus = b }

// bumpVersion 版本戳 +1；任务任何可见字段变更后调用。
func (m *TaskManager) bumpVersion() { m.version.Add(1) }

// ActiveCount 当前运行中 / 排队中的任务数（空闲回收与汇总用）。
func (m *TaskManager) ActiveCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := 0
	for _, t := range m.tasks {
		t.mu.Lock()
		if t.Status == StatusRunning || t.Status == StatusPending {
			n++
		}
		t.mu.Unlock()
	}
	return n
}

// publishTask 向总线推送任务列表变更事件；总线未绑定则静默。
func (m *TaskManager) publishTask() {
	if m.bus != nil {
		m.bus.publish("task", nil)
	}
}

// markDirty 标记任务列表待落盘；1s 防抖合并，避免一批任务同时结束 / 取消时重复全量写盘。
func (m *TaskManager) markDirty() {
	m.mu.Lock()
	m.persistDirty = true
	if m.persistTimer == nil {
		m.persistTimer = time.AfterFunc(time.Second, m.flushPersist)
	}
	m.mu.Unlock()
}

// flushPersist 取消未触发的防抖定时器并立即落盘；由定时器触发，或退出时强制调用。
func (m *TaskManager) flushPersist() {
	m.mu.Lock()
	if m.persistTimer != nil {
		m.persistTimer.Stop()
		m.persistTimer = nil
	}
	m.persistDirty = false
	m.mu.Unlock()
	m.persist()
}

// FlushPersist 强制把待落盘的任务状态写盘（程序退出清理前调用）。
func (m *TaskManager) FlushPersist() { m.flushPersist() }

// kindCap 某类任务允许同时运行的数量（默认实现：直接读上游全局配置）。
// 运行期由 TaskManager.capFn 提供读只读快照的版本，避免与「保存配置」并发读写同一结构体。
func kindCap(kind string) int {
	cfg := pcsconfig.Config
	switch kind {
	case "download":
		if cfg.MaxDownloadLoad >= 1 {
			return cfg.MaxDownloadLoad
		}
	case "upload":
		if cfg.MaxUploadLoad >= 1 {
			return cfg.MaxUploadLoad
		}
	case "transfer":
		// 转存并发改为读配置（默认 3）。上游原本写死 1，导致多个分享链接只能
		// 一个个排队跑完；放开后配合限流退避（见 share.go 的 retryOnFlood）
		// 既能让用户连续转存，又不会因过快触发百度风控。
		if cfg.MaxTransferLoad >= 1 {
			return cfg.MaxTransferLoad
		}
		return 3
	}
	return 1
}

// capOf 取某类任务的并发上限：优先用 Server 注入的快照读取实现，
// 避免在任务调度热路径上直接遍历上游全局配置（与保存配置并发会构成数据竞争）。
func (m *TaskManager) capOf(kind string) int {
	if m.capFn != nil {
		return m.capFn(kind)
	}
	return kindCap(kind)
}

// Add 创建任务并进入排队；pump 按并发上限决定是否立即启动。
// args 为传给本程序自身的命令行参数（不含程序名）。
func (m *TaskManager) Add(kind, title, detail, localDir string, args []string) (*Task, error) {
	uid := pcsconfig.Config.ActiveUser().UID
	m.mu.Lock()
	m.seq++
	t := &Task{
		ID:        fmt.Sprintf("%d", m.seq),
		Kind:      kind,
		Title:     title,
		Detail:    detail,
		LocalDir:  strings.TrimSpace(localDir),
		Args:      append([]string(nil), args...),
		UID:       uid,
		Status:    StatusPending,
		StartedAt: time.Now(),
		Files:     make(map[string]*FileProgress),
		mgr:       m,
	}
	// 转存任务：进程内有执行器时直接绑定，不再 fork 子进程；
	// 绑定失败（参数不合法）时保留为普通子进程任务，行为与旧版一致。
	if kind == "transfer" && m.transferExec != nil {
		if spec, perr := parseTransferArgs(args); perr == nil {
			t.run = func(task *Task) error { return m.transferExec(task, spec) }
		}
	}

	m.tasks = append(m.tasks, t)
	m.mu.Unlock()

	m.pump()
	m.markDirty()
	m.bumpVersion()
	m.publishTask()
	return t, nil
}

// pump 按 FIFO 启动排队中的任务，受各类并发上限约束；启动失败的任务直接置为失败。
func (m *TaskManager) pump() {
	m.mu.Lock()
	running := map[string]int{}
	for _, t := range m.tasks {
		t.mu.Lock()
		if t.Status == StatusRunning {
			running[t.Kind]++
		}
		t.mu.Unlock()
	}
	exe := m.exePath
	for _, t := range m.tasks {
		t.mu.Lock()
		if t.Status != StatusPending {
			t.mu.Unlock()
			continue
		}
		if running[t.Kind] >= m.capOf(t.Kind) {
			t.mu.Unlock()
			continue
		}
		t.mu.Unlock()

		if err := t.start(exe); err != nil {
			t.mu.Lock()
			t.Status = StatusFailed
			t.Message = "启动子进程失败: " + err.Error()
			t.EndedAt = time.Now()
			logErrKV("任务启动失败", map[string]any{"id": t.ID, "kind": t.Kind, "err": err.Error()})
			t.mu.Unlock()
			continue
		}
		running[t.Kind]++
	}
	m.mu.Unlock()
}

func (t *Task) start(exePath string) error {
	if t.run != nil {
		t.startInproc()
		return nil
	}
	pr, pw, err := os.Pipe()
	if err != nil {
		return err
	}
	cmd := exec.Command(exePath, t.Args...)
	cmd.Stdout = pw
	cmd.Stderr = pw
	cmd.Stdin = nil
	setChildAttrs(cmd)   // Windows 下以 CREATE_NO_WINDOW 启动，不弹黑框
	cmd.Env = childEnv() // 白名单过滤后的环境，不带入父进程敏感变量
	if err := cmd.Start(); err != nil {
		_ = pr.Close()
		_ = pw.Close()
		return err
	}
	_ = pw.Close() // 父进程关闭写端，子进程退出后读端才会 EOF
	t.mu.Lock()
	t.cmd = cmd
	t.Status = StatusRunning
	t.readDone = make(chan struct{})
	rd := t.readDone
	t.mu.Unlock()
	logInfoKV("任务启动", map[string]any{"id": t.ID, "kind": t.Kind, "uid": t.UID, "title": t.Title})
	go t.readLoop(pr, rd)
	go t.waitLoop(cmd)
	if t.mgr != nil {
		t.mgr.bumpVersion()
	}
	return nil
}

// startInproc 在当前进程内启动任务执行体（不 fork 子进程）。
// 与 start 的区别：没有管道、没有 waitLoop，状态由执行体返回值直接决定。
func (t *Task) startInproc() {
	ctx, cancel := context.WithCancel(context.Background())
	t.mu.Lock()
	run := t.run
	t.ctx = ctx
	t.cancelRun = cancel
	t.cmd = nil
	t.readDone = nil
	t.Status = StatusRunning
	t.lastActive = time.Now()
	t.mu.Unlock()

	if t.mgr != nil {
		t.mgr.bumpVersion()
		t.mgr.publishTask()
	}
	logInfoKV("进程内任务启动", map[string]any{"id": t.ID, "kind": t.Kind, "uid": t.UID, "title": t.Title})

	go func() {
		defer cancel()
		err := run(t)
		t.mu.Lock()
		canceled := t.canceled
		t.mu.Unlock()
		switch {
		case canceled || ctx.Err() != nil:
			t.complete(StatusCanceled, "已手动取消")
		case err != nil:
			t.complete(StatusFailed, err.Error())
		default:
			t.complete(StatusDone, "转存完成")
		}
	}()
}

// logf 供进程内任务写一行日志（与子进程输出同样进任务日志面板）。
func (t *Task) logf(format string, args ...any) {
	line := fmt.Sprintf(format, args...)
	t.mu.Lock()
	t.addLogLocked(line)
	t.lastActive = time.Now()
	t.mu.Unlock()
	if t.mgr != nil {
		t.mgr.bumpVersion()
		t.mgr.publishTask()
	}
}

// readLoop 按 \r 或 \n 切分子进程输出（原版进度条用 \r 刷新）
func (t *Task) readLoop(r *os.File, done chan struct{}) {
	defer close(done)
	defer r.Close()
	buf := make([]byte, 16*1024)
	var pending []byte
	for {
		n, err := r.Read(buf)
		if n > 0 {
			pending = append(pending, buf[:n]...)
			start := 0
			for i := 0; i < len(pending); i++ {
				if pending[i] == '\n' || pending[i] == '\r' {
					t.consume(string(pending[start:i]))
					start = i + 1
				}
			}
			if start > 0 {
				pending = append(pending[:0], pending[start:]...)
			}
			if len(pending) > 1<<20 { // 异常超长无换行输出，直接丢弃
				pending = pending[:0]
			}
		}
		if err != nil {
			break
		}
	}
	if len(pending) > 0 {
		t.consume(string(pending))
	}
}

var (
	reProgress = regexp.MustCompile(`^\[([^\]]+)\] ([↓↑]) (.+?)/(.+?) (\S+)/s in ([^,\s]+)(?:, left ([^\s.]+))?`)
	reQueueDl  = regexp.MustCompile(`^\[([^\]]+)\] 加入下载队列: (.+)$`)
	reQueueUl  = regexp.MustCompile(`^\[([^\]]+)\] 加入上传队列: (.+)$`)
	rePreDl    = regexp.MustCompile(`^\[([^\]]+)\] 准备下载: (.+)$`)
	rePreUl    = regexp.MustCompile(`^\[([^\]]+)\] 准备上传: (.+)$`)
	reDlDone   = regexp.MustCompile(`^\[([^\]]+)\] 下载完成, 保存位置: (.+)$`)
	reUlDone   = regexp.MustCompile(`^\[([^\]]+)\] (?:上传文件成功|秒传成功), 保存到网盘路径: (.+)$`)
	reSkipped  = regexp.MustCompile(`^\[([^\]]+)\] .*(跳过|已经存在)`)
	reEndSum   = regexp.MustCompile(`^(下载结束|上传结束), .+$`)
)

func (t *Task) fileLocked(id string) *FileProgress {
	fp, ok := t.Files[id]
	if !ok {
		fp = &FileProgress{ID: id, State: "pending"}
		t.Files[id] = fp
		t.FileOrder = append(t.FileOrder, id)
	}
	return fp
}

func (t *Task) addLogLocked(line string) {
	if len(t.Logs) >= maxTaskLogs {
		// 丢弃最旧的 1/4，避免每次都整体搬移
		drop := maxTaskLogs / 4
		t.Logs = append(t.Logs[:0], t.Logs[drop:]...)
	}
	t.Logs = append(t.Logs, line)
}

// consume 处理子进程输出的一行
//
// 解析优化（P1-4）：每条正则只跑一次 FindStringSubmatch，用 nil 判命中，
// 不再先 MatchString 再 FindStringSubmatch 跑两遍；非 "[" 开头的行直接入日志，
// 不进分组正则分支。
func (t *Task) consume(raw string) {
	line := strings.TrimSpace(raw)
	if line == "" || strings.Trim(line, ". ") == "" { // 进度条尾部的省略号
		return
	}

	t.mu.Lock()
	defer t.mu.Unlock()
	if t.Status != StatusRunning {
		return // 任务已结束，丢弃进程退出后残留的输出
	}
	t.lastActive = time.Now()

	if m := reProgress.FindStringSubmatch(line); m != nil {
		fp := t.fileLocked(m[1])
		fp.Done, fp.Total, fp.Speed, fp.Left = m[3], m[4], m[5], m[7]
		if v, err := parseSizeText(m[3]); err == nil {
			fp.DoneBytes = v
		}
		if v, err := parseSizeText(m[4]); err == nil {
			fp.TotalBytes = v
		}
		if fp.TotalBytes > 0 {
			p := float64(fp.DoneBytes) / float64(fp.TotalBytes) * 100
			if p > 100 {
				p = 100
			}
			fp.Percent = p
		}
		fp.State = "running"
		if t.mgr != nil {
			t.mgr.bumpVersion()
		}
		return // 进度行不入日志，避免刷屏
	}

	// 非分组行（无 "[" 前缀）：直接入日志，跳过分组正则。
	if !strings.HasPrefix(line, "[") {
		t.addLogLocked(line)
		if t.mgr != nil {
			t.mgr.bumpVersion()
		}
		return
	}

	if m := reQueueDl.FindStringSubmatch(line); m != nil {
		fp := t.fileLocked(m[1])
		if fp.Name == "" {
			fp.Name = m[2]
		}
	} else if m := reQueueUl.FindStringSubmatch(line); m != nil {
		fp := t.fileLocked(m[1])
		if fp.Name == "" {
			fp.Name = m[2]
		}
	} else if m := rePreDl.FindStringSubmatch(line); m != nil {
		fp := t.fileLocked(m[1])
		if fp.Name == "" || strings.HasPrefix(fp.Name, "/") {
			fp.Name = m[2]
		}
	} else if m := rePreUl.FindStringSubmatch(line); m != nil {
		fp := t.fileLocked(m[1])
		if fp.Name == "" || filepath.IsAbs(fp.Name) || strings.Contains(fp.Name, ":") {
			fp.Name = m[2]
		}
	} else if m := reDlDone.FindStringSubmatch(line); m != nil {
		fp := t.fileLocked(m[1])
		fp.State, fp.Percent, fp.Note = "done", 100, m[2]
		if fp.Name == "" || strings.HasPrefix(fp.Name, "/") {
			fp.Name = path.Base(strings.ReplaceAll(m[2], "\\", "/"))
		}
		t.addLogLocked(line)
	} else if m := reUlDone.FindStringSubmatch(line); m != nil {
		fp := t.fileLocked(m[1])
		fp.State, fp.Percent, fp.Note = "done", 100, m[2]
		if fp.Name == "" || filepath.IsAbs(fp.Name) {
			fp.Name = path.Base(strings.ReplaceAll(m[2], "\\", "/"))
		}
		t.addLogLocked(line)
	} else if m := reSkipped.FindStringSubmatch(line); m != nil && !strings.Contains(line, "跳过秒传失败") {
		if m[1] != "0" { // [0] 为整体提示行，不属于单个文件
			fp := t.fileLocked(m[1])
			fp.State, fp.Percent = "skipped", 100
		}
		t.addLogLocked(line)
	} else if m := reEndSum.FindStringSubmatch(line); m != nil {
		t.Message = line
		t.addLogLocked(line)
	} else {
		t.addLogLocked(line)
	}
	if t.mgr != nil {
		t.mgr.bumpVersion()
	}
}

func (t *Task) waitLoop(cmd *exec.Cmd) {
	err := cmd.Wait()
	// 等待 readLoop 把管道里剩余的输出读完，避免漏掉 "以下文件上传失败" 之类的结尾行
	t.mu.Lock()
	rd := t.readDone
	t.mu.Unlock()
	if rd != nil {
		select {
		case <-rd:
		case <-time.After(2 * time.Second):
		}
	}
	exitCode := 0
	if err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			exitCode = ee.ExitCode()
		} else {
			exitCode = -1
		}
	}

	t.mu.Lock()
	canceled := t.canceled
	msg := t.Message
	logs := append([]string(nil), t.Logs...)
	t.mu.Unlock()

	status := StatusDone
	if canceled {
		status = StatusCanceled
		msg = "已手动取消"
	} else if exitCode != 0 {
		status = StatusFailed
		if m := detectFailure(logs); m != "" {
			msg = m
		} else if msg == "" {
			msg = fmt.Sprintf("进程异常退出（退出码 %d）", exitCode)
		}
	} else if m := detectFailure(logs); m != "" {
		// 原版不少命令失败时只打印错误、退出码仍为 0，因此需要检查输出
		status = StatusFailed
		msg = m
	} else if msg == "" {
		msg = "执行完成"
	}

	// 兜底判断：原版 download / upload 在目标路径不存在或登录已失效时，不会返回非 0 退出码，
	// 也不会打印失败信息，只会输出 "下载结束, 时间: 0s, 数据总量: 0B" 之类的空结果。
	// 这里识别“没有任何文件被传输且总量为 0B”的情况，避免界面误报成功。
	if status == StatusDone && (t.Kind == "download" || t.Kind == "upload") {
		hasFile := false
		t.mu.Lock()
		for _, id := range t.FileOrder {
			if fp := t.Files[id]; fp != nil && fp.State != "pending" && fp.State != "failed" && fp.State != "skipped" {
				hasFile = true
				break
			}
		}
		t.mu.Unlock()
		if !hasFile && (strings.Contains(msg, "0B") || strings.Contains(msg, "0 B")) {
			status = StatusFailed
			msg = "未传输任何文件：目标路径可能不存在，或登录状态已失效（可展开日志查看）"
		}
	}

	t.complete(status, msg)
}

// complete 统一收尾：先判自动重试，再落终态、清理文件进度、写结构化日志。
// 子进程任务（waitLoop）与进程内任务（runInproc）共用，避免两套收尾逻辑走偏。
func (t *Task) complete(status, msg string) {
	// 自动重试：失败且非取消、未达配置上限、且不是登录态类致命错误时，退避后复用同一任务行重试。
	if status == StatusFailed && t.autoRetryAllowed(msg) {
		maxRetries := t.maxAutoRetry()
		t.mu.Lock()
		n := t.retryCount
		t.mu.Unlock()
		if maxRetries > 0 && n < maxRetries {
			backoff := 5*time.Second + time.Duration(n)*3*time.Second
			if backoff > 30*time.Second {
				backoff = 30 * time.Second
			}
			logWarnKV("任务自动重试", map[string]any{"id": t.ID, "kind": t.Kind, "attempt": n + 1, "title": t.Title})
			go func() {
				time.Sleep(backoff)
				if t.mgr != nil {
					t.mgr.relaunch(t)
				}
			}()
			return
		}
	}

	t.mu.Lock()
	t.Status = status
	t.Message = msg
	t.EndedAt = time.Now()
	for _, id := range t.FileOrder {
		fp := t.Files[id]
		if fp.State == "pending" || fp.State == "running" {
			if status == StatusDone {
				fp.State, fp.Percent = "done", 100
			} else {
				fp.State = "failed"
			}
		}
	}
	t.mu.Unlock()

	if t.mgr != nil {
		t.mgr.markDirty()
		t.mgr.pump()
		t.mgr.bumpVersion()
		t.mgr.publishTask()
	}

	// 结构化收尾日志：耗时、累计字节、终态、账号归属一并落字段，便于按任务 ID 检索。
	// 时间与字节都在锁内取，避免与并发收尾/进度解析读写同一字段（race detector 会报）。
	t.mu.Lock()
	startedAt, endedAt := t.StartedAt, t.EndedAt
	doneBytes := int64(0)
	for _, fp := range t.Files {
		doneBytes += fp.DoneBytes
	}
	t.mu.Unlock()
	elapsed := endedAt.Sub(startedAt).Seconds()
	logInfoKV("任务结束", map[string]any{
		"id":         t.ID,
		"kind":       t.Kind,
		"uid":        t.UID,
		"status":     status,
		"elapsed_s":  int64(elapsed),
		"done_bytes": doneBytes,
		"title":      t.Title,
	})
}

// maxAutoRetry 自动重试上限：走快照读取，避免与保存配置并发读写全局配置结构体。
func (t *Task) maxAutoRetry() int {
	if t.mgr != nil && t.mgr.retryFn != nil {
		return t.mgr.retryFn()
	}
	return pcsconfig.Config.GuiAutoRetry
}

// autoRetryAllowed 判断失败原因是否适合自动重试；登录态失效类错误重试无意义，直接排除。
func (t *Task) autoRetryAllowed(msg string) bool {
	fatal := []string{"未登录", "请先登录", "未设置任何百度帐号", "user is not authorized"}
	for _, f := range fatal {
		if strings.Contains(msg, f) {
			return false
		}
	}
	return true
}

// failureMarkers 原版 CLI 常见的失败输出特征
var failureMarkers = []string{
	"以下文件下载失败", "以下文件上传失败", "未登录", "请先登录", "未设置任何百度帐号",
	"链接格式非法", "链接地址或提取码非法", "秒传已不再被支持", "失败: ", "失败：", "错误: ", "错误：",
	"user is not authorized", "panic:", "no such file", "cannot find",
}

func detectFailure(logs []string) string {
	for i := len(logs) - 1; i >= 0; i-- {
		l := logs[i]
		if l == "" || strings.HasPrefix(l, "[0] 提示") {
			continue
		}
		// 正常流程里带"失败"但不算失败的行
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

// parseSizeText 解析 "1.23MB" 这类大小文本为字节数
func parseSizeText(s string) (int64, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, fmt.Errorf("空大小")
	}
	i := 0
	for i < len(s) && ((s[i] >= '0' && s[i] <= '9') || s[i] == '.') {
		i++
	}
	if i == 0 {
		return 0, fmt.Errorf("无效大小: %q", s)
	}
	num, err := strconv.ParseFloat(s[:i], 64)
	if err != nil {
		return 0, err
	}
	unit := strings.ToUpper(strings.TrimSpace(s[i:]))
	unit = strings.ReplaceAll(unit, "IB", "B") // KiB -> KB
	var mult float64
	switch unit {
	case "", "B":
		mult = 1
	case "K", "KB":
		mult = 1 << 10
	case "M", "MB":
		mult = 1 << 20
	case "G", "GB":
		mult = 1 << 30
	case "T", "TB":
		mult = 1 << 40
	case "P", "PB":
		mult = 1 << 50
	default:
		return 0, fmt.Errorf("未知单位: %q", unit)
	}
	return int64(num * mult), nil
}

// Cancel 终止任务对应的子进程；排队中的任务直接标记取消。
func (t *Task) Cancel() {
	t.mu.Lock()
	if t.Status != StatusRunning && t.Status != StatusPending {
		t.mu.Unlock()
		return
	}
	if t.canceled {
		t.mu.Unlock()
		return
	}
	t.canceled = true
	// 排队任务没有子进程、也没有 waitLoop 接管，直接在此置为取消态；
	// 运行中任务的取消态由 waitLoop 等子进程退出后置位。
	if t.Status == StatusPending {
		t.Status = StatusCanceled
		t.EndedAt = time.Now()
	}
	cmd := t.cmd
	cancelRun := t.cancelRun
	t.mu.Unlock()

	// 进程内任务没有子进程，靠 context 取消；执行体在每个网络请求前后检查
	if cancelRun != nil {
		cancelRun()
	}
	if cmd != nil && cmd.Process != nil {
		// 先尝试优雅退出，宽限后仍存活再强杀进程树
		gracefulKill(cmd)
	}
	if t.mgr != nil {
		t.mgr.markDirty()
		t.mgr.pump()
		t.mgr.bumpVersion()
		t.mgr.publishTask()
	}
	logWarnKV("任务取消", map[string]any{"id": t.ID, "kind": t.Kind, "uid": t.UID, "title": t.Title})
}

// KillAll 退出程序时终止所有仍在运行 / 排队的子进程
func (m *TaskManager) KillAll() {
	m.mu.Lock()
	list := append([]*Task(nil), m.tasks...)
	m.mu.Unlock()
	for _, t := range list {
		t.mu.Lock()
		running := t.Status == StatusRunning
		cmd := t.cmd
		cancelRun := t.cancelRun
		t.mu.Unlock()
		// 进程内任务（如分享转存）没有子进程，只能靠 context 取消；
		// 漏掉这一支会让转存 goroutine 在退出后继续跑，被 os.Exit 硬切在半路。
		if cancelRun != nil {
			cancelRun()
		}
		if running && cmd != nil && cmd.Process != nil {
			gracefulKill(cmd)
		}
	}
}

func (m *TaskManager) Get(id string) *Task {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, t := range m.tasks {
		if t.ID == id {
			return t
		}
	}
	return nil
}

// relaunch 重置任务记录以便按原参数重新执行（自动重试用），保持同一任务行与历史日志。
func (m *TaskManager) relaunch(t *Task) {
	m.mu.Lock()
	t.mu.Lock()
	t.retryCount++
	t.Status = StatusPending
	t.Message = ""
	t.EndedAt = time.Time{}
	t.canceled = false
	t.cmd = nil
	t.readDone = nil
	t.Files = make(map[string]*FileProgress)
	t.FileOrder = nil
	t.lastActive = time.Time{}
	t.mu.Unlock()
	m.mu.Unlock()

	m.markDirty()
	m.pump()
	m.bumpVersion()
	m.publishTask()
}

// CancelAll 取消所有运行中 / 排队中的任务（批量暂停）
func (m *TaskManager) CancelAll() {
	m.mu.Lock()
	list := append([]*Task(nil), m.tasks...)
	m.mu.Unlock()
	for _, t := range list {
		t.mu.Lock()
		active := t.Status == StatusRunning || t.Status == StatusPending
		t.mu.Unlock()
		if active {
			t.Cancel()
		}
	}
}

// RetryAllFailed 把所有失败 / 取消 / 中断的任务按原参数重新发起（批量重试）
func (m *TaskManager) RetryAllFailed() {
	m.mu.Lock()
	list := append([]*Task(nil), m.tasks...)
	m.mu.Unlock()
	// 去重：同一标题 + 同类任务已处于运行/排队时不再叠加，
	// 避免用户连点两次「重试全部」就多出一整套重复任务。
	active := map[string]bool{}
	for _, t := range list {
		t.mu.Lock()
		if t.Status == StatusRunning || t.Status == StatusPending {
			active[t.Kind+"\x00"+t.Title] = true
		}
		t.mu.Unlock()
	}
	for _, t := range list {
		t.mu.Lock()
		can := t.Status == StatusFailed || t.Status == StatusCanceled || t.Status == StatusInterrupted
		localDir := t.LocalDir
		kind, title, detail := t.Kind, t.Title, t.Detail
		args := append([]string(nil), t.Args...)
		t.mu.Unlock()
		if !can {
			continue
		}
		if active[kind+"\x00"+title] {
			continue
		}
		if _, err := m.Add(kind, title, detail, localDir, args); err != nil {
			logWarn("批量重试失败: %s", title)
		}
	}
}

// Stats 汇总当前任务的运行 / 完成 / 失败数量与累计传输字节
func (m *TaskManager) Stats() map[string]any {
	m.mu.Lock()
	list := append([]*Task(nil), m.tasks...)
	m.mu.Unlock()
	var running, pending, done, failed, canceled, stalled int
	var bytes int64
	for _, t := range list {
		s := t.Snapshot()
		bytes += s.DoneBytes
		switch s.Status {
		case StatusRunning:
			running++
			if s.Stalled {
				stalled++
			}
		case StatusPending:
			pending++
		case StatusDone:
			done++
		case StatusFailed:
			failed++
		case StatusCanceled:
			canceled++
		}
	}
	return map[string]any{
		"running": running, "pending": pending, "done": done,
		"failed": failed, "canceled": canceled, "stalled": stalled,
		"doneBytes": bytes, "total": len(list),
	}
}

// RemoveFinished 删除指定任务（仅限已结束的）或全部已结束任务
func (m *TaskManager) RemoveFinished(id string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	kept := m.tasks[:0]
	for _, t := range m.tasks {
		t.mu.Lock()
		finished := t.Status != StatusRunning
		t.mu.Unlock()
		if finished && (id == "" || t.ID == id) {
			continue
		}
		kept = append(kept, t)
	}
	m.tasks = kept
	m.bumpVersion()
	m.publishTask()
}

func (m *TaskManager) Snapshots() []TaskSnapshot {
	m.mu.Lock()
	list := append([]*Task(nil), m.tasks...)
	m.mu.Unlock()
	out := make([]TaskSnapshot, 0, len(list))
	for i := len(list) - 1; i >= 0; i-- { // 新任务在前
		out = append(out, list[i].Snapshot())
	}
	return out
}

func (t *Task) Snapshot() TaskSnapshot {
	t.mu.Lock()
	defer t.mu.Unlock()
	s := TaskSnapshot{
		ID:        t.ID,
		Kind:      t.Kind,
		Title:     t.Title,
		Detail:    t.Detail,
		LocalDir:  t.LocalDir,
		Status:    t.Status,
		Message:   t.Message,
		Command:   formatArgs(t.Args),
		UID:       t.UID,
		StartedAt: t.StartedAt.UnixMilli(),
		Logs:      append([]string{}, t.Logs...),
		Files:     make([]FileProgress, 0, len(t.FileOrder)),
	}
	// 排队 / 中断任务尚未真正运行，耗时记 0
	if t.Status == StatusPending || t.Status == StatusInterrupted {
		s.Elapsed = 0
	} else {
		s.Elapsed = time.Since(t.StartedAt).Seconds()
	}
	if !t.EndedAt.IsZero() {
		s.EndedAt = t.EndedAt.UnixMilli()
		s.Elapsed = t.EndedAt.Sub(t.StartedAt).Seconds()
	}
	var sum float64
	var doneBytes int64
	for _, id := range t.FileOrder {
		fp := *t.Files[id]
		s.Files = append(s.Files, fp)
		sum += fp.Percent
		doneBytes += fp.DoneBytes
	}
	switch {
	case t.Status == StatusDone:
		s.Percent = 100
	case len(s.Files) > 0:
		s.Percent = sum / float64(len(s.Files))
	}
	s.RetryCount = t.retryCount
	s.DoneBytes = doneBytes
	// 卡死判定：运行中且超过 stallTimeout 没有任何输出（不改动任务状态，仅标记供前端提示）
	if t.Status == StatusRunning && !t.lastActive.IsZero() && time.Since(t.lastActive) > stallTimeout {
		s.Stalled = true
	}
	return s
}

func formatArgs(args []string) string {
	parts := make([]string, 0, len(args)+1)
	parts = append(parts, "BaiduPCS-X2.exe")
	for _, a := range args {
		if a == "" || strings.ContainsAny(a, " \t\"") {
			parts = append(parts, `"`+strings.ReplaceAll(a, `"`, `\"`)+`"`)
		} else {
			parts = append(parts, a)
		}
	}
	return strings.Join(parts, " ")
}

func decodeBody(r *http.Request, v any) error {
	defer r.Body.Close()
	data, err := io.ReadAll(io.LimitReader(r.Body, 8<<20))
	if err != nil {
		return err
	}
	if len(data) == 0 {
		return fmt.Errorf("请求内容为空")
	}
	if err := json.Unmarshal(data, v); err != nil {
		return fmt.Errorf("请求格式错误: %v", err)
	}
	return nil
}

// ---------- 任务相关 API ----------

func (s *Server) apiTasks(w http.ResponseWriter, _ *http.Request) {
	ok(w, map[string]any{"tasks": s.tasks.Snapshots(), "version": s.tasks.version.Load()})
}

func (s *Server) apiTaskCancel(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID string `json:"id"`
	}
	if err := decodeBody(r, &req); err != nil {
		fail(w, err)
		return
	}
	t := s.tasks.Get(req.ID)
	if t == nil {
		fail(w, fmt.Errorf("任务不存在"))
		return
	}
	t.Cancel()
	ok(w, t.Snapshot())
}

func (s *Server) apiTaskClear(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID string `json:"id"`
	}
	if err := decodeBody(r, &req); err != nil {
		fail(w, err)
		return
	}
	s.tasks.RemoveFinished(req.ID)
	ok(w, map[string]any{"tasks": s.tasks.Snapshots()})
}

// apiTaskRetry 用原参数重新发起失败 / 取消 / 中断的任务
func (s *Server) apiTaskRetry(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID string `json:"id"`
	}
	if err := decodeBody(r, &req); err != nil {
		fail(w, err)
		return
	}
	t := s.tasks.Get(req.ID)
	if t == nil {
		fail(w, fmt.Errorf("任务不存在"))
		return
	}
	t.mu.Lock()
	canRetry := t.Status == StatusFailed || t.Status == StatusCanceled || t.Status == StatusInterrupted
	kind, title, detail, args := t.Kind, t.Title, t.Detail, append([]string(nil), t.Args...)
	localDir := t.LocalDir
	t.mu.Unlock()
	if !canRetry {
		fail(w, fmt.Errorf("当前任务状态不可重试"))
		return
	}
	nt, err := s.tasks.Add(kind, title, detail, localDir, args)
	if err != nil {
		fail(w, err)
		return
	}
	logInfoKV("任务重试", map[string]any{"source": req.ID, "kind": kind, "title": title})
	ok(w, nt.Snapshot())
}

func newTaskResult(w http.ResponseWriter, t *Task, err error) {
	if err != nil {
		fail(w, err)
		return
	}
	ok(w, t.Snapshot())
}

func (s *Server) apiDownload(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Paths     []string `json:"paths"`
		SaveTo    string   `json:"saveTo"`
		Overwrite bool     `json:"overwrite"`
		FullPath  bool     `json:"fullPath"`
		NoCheck   bool     `json:"noCheck"`
		MTime     bool     `json:"mtime"`
		Test      bool     `json:"test"`
		Parallel  int      `json:"parallel"`
		Load      int      `json:"load"`
		Retry     int      `json:"retry"`
	}
	if err := decodeBody(r, &req); err != nil {
		fail(w, err)
		return
	}
	if len(req.Paths) == 0 {
		fail(w, fmt.Errorf("请选择要下载的文件或文件夹"))
		return
	}
	if req.Parallel < 0 || req.Parallel > 64 || req.Load < 0 || req.Load > 64 {
		fail(w, fmt.Errorf("线程数或同时下载数超出范围（0-64）"))
		return
	}
	paths := make([]string, 0, len(req.Paths))
	for _, p := range req.Paths {
		c := cleanRemotePath(p)
		if c == "/" {
			fail(w, fmt.Errorf("不能直接下载根目录，请进入具体文件夹后选择"))
			return
		}
		paths = append(paths, c)
	}

	args := []string{"download"}
	if req.Overwrite {
		args = append(args, "--ow")
	}
	if req.FullPath {
		args = append(args, "--fullpath")
	}
	if req.NoCheck {
		args = append(args, "--nocheck")
	}
	if req.MTime {
		args = append(args, "--mtime")
	}
	if req.Test {
		args = append(args, "--test")
	}
	if req.Parallel > 0 {
		args = append(args, fmt.Sprintf("--p=%d", req.Parallel))
	}
	if req.Load > 0 {
		args = append(args, fmt.Sprintf("--l=%d", req.Load))
	}
	if req.Retry > 0 {
		args = append(args, fmt.Sprintf("--retry=%d", req.Retry))
	}
	saveTo := strings.TrimSpace(req.SaveTo)
	if saveTo != "" {
		saveTo = filepath.Clean(saveTo)
		if !filepath.IsAbs(saveTo) {
			fail(w, fmt.Errorf("保存目录必须是绝对路径，例如 D:\\Downloads"))
			return
		}
		args = append(args, "--saveto="+saveTo)
	}
	args = append(args, paths...)

	title := fmt.Sprintf("下载 %d 个项目", len(paths))
	detail := paths[0]
	if len(paths) > 1 {
		detail = fmt.Sprintf("%s 等 %d 项", paths[0], len(paths))
	} else {
		title = "下载 " + path.Base(paths[0])
	}
	if saveTo != "" {
		detail += "  →  " + saveTo
	}
	// 未显式指定保存目录时，回退到全局下载目录，便于「打开目录」定位
	localDir := saveTo
	if localDir == "" {
		localDir = s.snapshot().SaveDir
	}
	t, err := s.tasks.Add("download", title, detail, localDir, args)
	newTaskResult(w, t, err)
}

func (s *Server) apiUpload(w http.ResponseWriter, r *http.Request) {
	var req struct {
		LocalPaths []string `json:"localPaths"`
		TargetDir  string   `json:"targetDir"`
		Policy     string   `json:"policy"`
		Parallel   int      `json:"parallel"`
		Load       int      `json:"load"`
		NoRapid    bool     `json:"norapid"`
		Retry      int      `json:"retry"`
	}
	if err := decodeBody(r, &req); err != nil {
		fail(w, err)
		return
	}
	if len(req.LocalPaths) == 0 {
		fail(w, fmt.Errorf("请选择要上传的本地文件或文件夹"))
		return
	}
	if req.Parallel < 0 || req.Parallel > 64 || req.Load < 0 || req.Load > 64 {
		fail(w, fmt.Errorf("线程数或同时上传数超出范围（0-64）"))
		return
	}
	switch req.Policy {
	case "", "skip", "overwrite", "rsync":
	default:
		fail(w, fmt.Errorf("同名文件策略只能是 skip / overwrite / rsync"))
		return
	}
	target := cleanRemotePath(req.TargetDir)
	local := make([]string, 0, len(req.LocalPaths))
	for _, p := range req.LocalPaths {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		abs, err := filepath.Abs(p)
		if err != nil {
			fail(w, fmt.Errorf("无效的本地路径: %s", p))
			return
		}
		if _, err := os.Stat(abs); err != nil {
			fail(w, fmt.Errorf("本地路径不存在或无法访问: %s", abs))
			return
		}
		local = append(local, filepath.ToSlash(abs))
	}
	if len(local) == 0 {
		fail(w, fmt.Errorf("请选择要上传的本地文件或文件夹"))
		return
	}

	args := []string{"upload"}
	if req.Policy != "" {
		args = append(args, "--policy="+req.Policy)
	}
	if req.Parallel > 0 {
		args = append(args, fmt.Sprintf("--p=%d", req.Parallel))
	}
	if req.Load > 0 {
		args = append(args, fmt.Sprintf("--l=%d", req.Load))
	}
	if req.NoRapid {
		args = append(args, "--norapid")
	}
	if req.Retry > 0 {
		args = append(args, fmt.Sprintf("--retry=%d", req.Retry))
	}
	args = append(args, local...)
	args = append(args, target)

	title := fmt.Sprintf("上传 %d 个项目", len(local))
	detail := filepath.Base(local[0]) + "  →  " + target
	t, err := s.tasks.Add("upload", title, detail, "", args)
	newTaskResult(w, t, err)
}

func (s *Server) apiTransfer(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Link     string `json:"link"`
		Pwd      string `json:"pwd"`
		Dir      string `json:"dir"`
		Download bool   `json:"download"`
		Collect  bool   `json:"collect"`
		Rname    bool   `json:"rname"`
		// v4.5 选择性转存：前端先调 /api/share/parse 列出分享内文件，
		// 这里只接收用户勾选的 fsid 与文件名，避免"一勾全转"。
		FsIDs []int64  `json:"fsids"`
		Names []string `json:"names"`
	}
	if err := decodeBody(r, &req); err != nil {
		fail(w, err)
		return
	}
	link := strings.TrimSpace(req.Link)
	pwd := strings.TrimSpace(req.Pwd)
	if link == "" {
		fail(w, fmt.Errorf("请输入分享链接"))
		return
	}
	// 提取码长度不再硬性限制 4 位，非法时交由百度接口返回错误
	dir := cleanRemotePath(req.Dir)
	if dir == "/" {
		dir = "/我的转存"
	}

	// 选择性转存：走进程内执行器，不 fork 子进程、不改工作目录、不重读配置。
	if len(req.FsIDs) > 0 {
		if _, err := requireLogin(); err != nil {
			fail(w, err)
			return
		}
		spec := transferSpec{
			Link:     link,
			Pwd:      pwd,
			Dir:      dir,
			FsIDs:    req.FsIDs,
			Names:    req.Names,
			Collect:  req.Collect,
			Download: req.Download,
		}
		args, aerr := buildTransferArgs(spec)
		if aerr != nil {
			fail(w, aerr)
			return
		}
		title := "转存分享链接"
		if len(req.Names) == 1 && strings.TrimSpace(req.Names[0]) != "" {
			title = "转存 " + req.Names[0]
		}
		detail := fmt.Sprintf("选中 %d 项 → %s", len(req.FsIDs), dir)
		t, terr := s.tasks.Add("transfer", title, detail, "", args)
		newTaskResult(w, t, terr)
		return
	}

	// 旧路径（未传 fsids，兼容全量转存）：尽力预建转存目录
	if pcs, err := requireLogin(); err == nil {
		_ = pcs.Mkdir(dir)
	}

	// 原版 transfer 会保存到"当前工作目录"，把它切到目标目录
	s.opMu.Lock()
	cfg := pcsconfig.Config
	u := cfg.ActiveUser()
	if u.UID == 0 {
		s.opMu.Unlock()
		fail(w, fmt.Errorf("请先登录百度帐号"))
		return
	}
	if u.Workdir != dir {
		u.Workdir = dir
		if err := cfg.Save(); err != nil {
			s.opMu.Unlock()
			fail(w, fmt.Errorf("保存配置失败: %v", err))
			return
		}
	}
	s.opMu.Unlock()

	args := []string{"transfer"}
	if req.Download {
		args = append(args, "--download")
	}
	if req.Collect {
		args = append(args, "--collect")
	}
	if req.Rname {
		args = append(args, "--rname")
	}
	args = append(args, link)
	if pwd != "" {
		args = append(args, pwd)
	}
	title := "转存分享链接"
	detail := "保存到 " + dir
	t, err := s.tasks.Add("transfer", title, detail, "", args)
	newTaskResult(w, t, err)
}
