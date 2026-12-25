//go:build !windows

package pcsgui

import (
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/qjfoidnh/BaiduPCS-Go/internal/pcsconfig"
)

// 本文件覆盖 v4.5「选择性转存 + 进程内执行」的纯逻辑部分：
// 参数编解码、并发上限读配置、进程内任务的生命周期与取消。

// TestTransferArgsRoundTrip 参数编解码必须可逆：任务持久化后重试 / 重启恢复全靠它重建执行体。
func TestTransferArgsRoundTrip(t *testing.T) {
	spec := transferSpec{
		Link:     "https://pan.baidu.com/s/1AbCdEfGhIjK",
		Pwd:      "abcd",
		Dir:      "/我的转存/电影",
		FsIDs:    []int64{111, 222},
		Names:    []string{"a.mkv", "b,c.mkv"}, // 名字里带逗号，验证不是靠逗号分隔
		Collect:  true,
		Download: true,
	}
	args, err := buildTransferArgs(spec)
	if err != nil {
		t.Fatalf("buildTransferArgs: %v", err)
	}
	got, err := parseTransferArgs(args)
	if err != nil {
		t.Fatalf("parseTransferArgs: %v", err)
	}
	if got.Link != spec.Link || got.Pwd != spec.Pwd || got.Dir != spec.Dir {
		t.Fatalf("基础字段不一致: %+v", got)
	}
	if len(got.FsIDs) != 2 || got.FsIDs[0] != 111 || got.FsIDs[1] != 222 {
		t.Fatalf("fsid 还原失败: %v", got.FsIDs)
	}
	if len(got.Names) != 2 || got.Names[1] != "b,c.mkv" {
		t.Fatalf("文件名还原失败: %v", got.Names)
	}
	if !got.Collect || !got.Download {
		t.Fatalf("开关丢失: %+v", got)
	}

	// 缺 fsid 视为不合法：调用方据此退回子进程老路径，不会执行半个转存
	if _, err := parseTransferArgs([]string{"transfer", "--link=x"}); err == nil {
		t.Fatal("缺少 fsids 应报错")
	}
	if _, err := buildTransferArgs(transferSpec{Link: "x"}); err == nil {
		t.Fatal("未勾选文件应报错")
	}
}

// TestKindCapTransferFromConfig 转存并发必须跟随配置（用户抱怨的“转存还要排队”由此可解）。
func TestKindCapTransferFromConfig(t *testing.T) {
	old := pcsconfig.Config.MaxTransferLoad
	defer func() { pcsconfig.Config.MaxTransferLoad = old }()

	for _, n := range []int{1, 3, 5} {
		pcsconfig.Config.MaxTransferLoad = n
		if got := kindCap("transfer"); got != n {
			t.Fatalf("MaxTransferLoad=%d 时 kindCap(transfer)=%d", n, got)
		}
	}
	// 非法值（0 / 负数）必须回落到默认 3，而不是把并发锁死成 0（那样任务永远起不来）
	pcsconfig.Config.MaxTransferLoad = 0
	if got := kindCap("transfer"); got != 3 {
		t.Fatalf("非法配置应回落 3，实际 %d", got)
	}
}

// TestInprocTaskLifecycle 进程内任务不 fork 子进程：跑完置 done、失败置 failed、取消置 canceled。
func TestInprocTaskLifecycle(t *testing.T) {
	m := NewTaskManager("/bin/true")
	defer m.KillAll()

	// 1) 成功
	m.transferExec = func(task *Task, spec transferSpec) error {
		task.logf("模拟转存 %d 项", len(spec.FsIDs))
		return nil
	}
	args, _ := buildTransferArgs(transferSpec{Link: "https://pan.baidu.com/s/1AbCdEfGhIjK", Pwd: "abcd", FsIDs: []int64{1}})
	task, err := m.Add("transfer", "转存测试", "detail", "", args)
	if err != nil {
		t.Fatal(err)
	}
	waitStatus(t, task, StatusDone, 3*time.Second)
	if task.Snapshot().Message == "" {
		t.Fatal("完成态应带结论文案")
	}

	// 2) 失败
	m.transferExec = func(task *Task, spec transferSpec) error { return errors.New("网络错误") }
	task2, _ := m.Add("transfer", "转存失败测试", "detail", "", args)
	waitStatus(t, task2, StatusFailed, 3*time.Second)

	// 3) 取消：执行体阻塞在 ctx 上，取消后必须落到 canceled 而不是一直 running
	m.transferExec = func(task *Task, spec transferSpec) error {
		<-task.ctx.Done()
		return task.ctx.Err()
	}
	task3, _ := m.Add("transfer", "转存取消测试", "detail", "", args)
	waitStatus(t, task3, StatusRunning, 3*time.Second)
	task3.Cancel()
	waitStatus(t, task3, StatusCanceled, 3*time.Second)
}

// TestInprocTaskParallel 转存并发上限生效：3 路并发时第 4 个应排队等待。
func TestInprocTaskParallel(t *testing.T) {
	old := pcsconfig.Config.MaxTransferLoad
	defer func() { pcsconfig.Config.MaxTransferLoad = old }()
	pcsconfig.Config.MaxTransferLoad = 3

	m := NewTaskManager("/bin/true")
	defer m.KillAll()

	var mu sync.Mutex
	running, peak := 0, 0
	m.transferExec = func(task *Task, spec transferSpec) error {
		mu.Lock()
		running++
		if running > peak {
			peak = running
		}
		mu.Unlock()
		time.Sleep(150 * time.Millisecond)
		mu.Lock()
		running--
		mu.Unlock()
		return nil
	}

	args, _ := buildTransferArgs(transferSpec{Link: "https://pan.baidu.com/s/1AbCdEfGhIjK", Pwd: "abcd", FsIDs: []int64{1}})
	var tasks []*Task
	for i := 0; i < 6; i++ {
		tk, err := m.Add("transfer", "并发测试", "", "", args)
		if err != nil {
			t.Fatal(err)
		}
		tasks = append(tasks, tk)
	}
	for _, tk := range tasks {
		waitStatus(t, tk, StatusDone, 6*time.Second)
	}
	mu.Lock()
	defer mu.Unlock()
	if peak != 3 {
		t.Fatalf("并发峰值应为 3，实际 %d", peak)
	}
}

// TestShareParseResultJSON 前端依赖 fsid/name/isdir/size 字段名，改错前端就点不动了。
func TestShareParseResultJSON(t *testing.T) {
	raw, err := json.Marshal(shareParseResult{Dir: "/", HasMore: false})
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{`"dir"`, `"hasMore"`, `"entries"`, `"shorturl"`} {
		if !strings.Contains(string(raw), key) {
			t.Fatalf("响应字段缺失 %s: %s", key, raw)
		}
	}
}

// waitStatus 轮询等待任务到达目标状态（进程内任务异步收尾，避免固定 sleep 造成偶发失败）。
func waitStatus(t *testing.T, task *Task, want string, d time.Duration) {
	t.Helper()
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		if task.Snapshot().Status == want {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("任务未在 %v 内到达 %s，当前 %s（msg=%s）", d, want, task.Snapshot().Status, task.Snapshot().Message)
}
