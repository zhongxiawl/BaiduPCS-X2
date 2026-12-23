//go:build !windows

package pcsgui

import (
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/qjfoidnh/BaiduPCS-Go/internal/pcsconfig"
)

// 本文件覆盖 TaskManager 的并发调度：并发上限、排队补位、排队任务取消、
// 并发 Add 竞态、历史任务恢复（中断态 + 序号接续）。配合 `go test -race` 运行。

// slowScript 生成一个约 sleep 1.5 秒后正常退出的假子进程脚本，用于观察 running 态与排队补位。
func slowScript(t *testing.T, dir string) string {
	t.Helper()
	script := filepath.Join(dir, "fake-slow.sh")
	if err := os.WriteFile(script, []byte(`#!/bin/sh
printf '[0] 准备下载: /电影/大片.mkv\n'
sleep 1.5
printf '[0] 下载完成, 保存位置: /tmp/大片.mkv\n'
`), 0o755); err != nil {
		t.Fatal(err)
	}
	return script
}

// quickScript 生成立即退出 0 的假子进程，用于并发 Add 不残留子进程。
func quickScript(t *testing.T, dir string) string {
	t.Helper()
	script := filepath.Join(dir, "fake-quick.sh")
	if err := os.WriteFile(script, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return script
}

// TestConcurrencyCap：下载并发上限为 1 时，两个下载任务同一时刻只能有一个 running，另一个 pending。
func TestConcurrencyCap(t *testing.T) {
	dir := t.TempDir()
	m := NewTaskManager(slowScript(t, dir))

	if _, err := m.Add("download", "任务一", "detail", "", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Add("download", "任务二", "detail", "", nil); err != nil {
		t.Fatal(err)
	}

	time.Sleep(300 * time.Millisecond)
	var running, pending int
	for _, s := range m.Snapshots() {
		switch s.Status {
		case StatusRunning:
			running++
		case StatusPending:
			pending++
		}
	}
	if running != 1 || pending != 1 {
		t.Fatalf("并发上限=1 时应 1 running / 1 pending，实际 running=%d pending=%d", running, pending)
	}
}

// TestQueueFillsAfterFinish：第一个任务结束后，排队中的第二个应补位启动（pending → running）。
func TestQueueFillsAfterFinish(t *testing.T) {
	dir := t.TempDir()
	m := NewTaskManager(slowScript(t, dir))

	if _, err := m.Add("download", "任务一", "detail", "", nil); err != nil {
		t.Fatal(err)
	}
	t2, err := m.Add("download", "任务二", "detail", "", nil)
	if err != nil {
		t.Fatal(err)
	}

	time.Sleep(300 * time.Millisecond)
	if got := t2.Snapshot().Status; got != StatusPending {
		t.Fatalf("第二个任务应排队 pending，实际 %s", got)
	}

	// 等第一个脚本结束并触发 pump 补位
	time.Sleep(1800 * time.Millisecond)
	var statuses []string
	for _, s := range m.Snapshots() {
		statuses = append(statuses, s.Status)
	}
	// 第一个已结束（done），第二个应已补位（running 或刚结束）
	if statuses[1] != StatusDone {
		t.Fatalf("第一个任务应已 done，实际 %v", statuses)
	}
	if statuses[0] != StatusRunning && statuses[0] != StatusDone {
		t.Fatalf("第二个任务应补位 running/done，实际 %v", statuses)
	}
}

// TestCancelPending：排队中的任务取消后直接置 canceled，不拉子进程。
func TestCancelPending(t *testing.T) {
	dir := t.TempDir()
	m := NewTaskManager(slowScript(t, dir))

	if _, err := m.Add("download", "任务一", "detail", "", nil); err != nil {
		t.Fatal(err)
	}
	t2, err := m.Add("download", "任务二", "detail", "", nil)
	if err != nil {
		t.Fatal(err)
	}

	time.Sleep(300 * time.Millisecond)
	t2.Cancel()

	s := t2.Snapshot()
	if s.Status != StatusCanceled {
		t.Fatalf("排队任务取消后应为 canceled，实际 %s", s.Status)
	}
	if t2.cmd != nil {
		t.Error("排队取消不应创建子进程")
	}
}

// TestConcurrentAddRace：多 goroutine 同时 Add，任务全部入列且无竞态（需 -race）。
func TestConcurrentAddRace(t *testing.T) {
	dir := t.TempDir()
	m := NewTaskManager(quickScript(t, dir))

	const n = 20
	var wg sync.WaitGroup
	wg.Add(n)
	for i := 0; i < n; i++ {
		go func() {
			defer wg.Done()
			_, _ = m.Add("upload", "并发任务", "detail", "", nil)
		}()
	}
	wg.Wait()

	if got := len(m.Snapshots()); got != n {
		t.Fatalf("应入列 %d 个任务，实际 %d", n, got)
	}
}

// TestRestoreInterrupted：上次未结束的任务恢复为中断态；序号从历史最大值接续，不冲突。
func TestRestoreInterrupted(t *testing.T) {
	dir := t.TempDir()
	// 把配置目录指到临时目录，避免污染真实配置
	if err := os.Setenv(pcsconfig.EnvConfigDir, dir); err != nil {
		t.Fatal(err)
	}
	defer os.Unsetenv(pcsconfig.EnvConfigDir)

	records := `[
		{
			"id": "1", "kind": "download", "title": "历史任务", "detail": "detail",
			"args": ["d", "/x"], "uid": 123, "status": "running", "message": "",
			"startedAt": 1700000000000, "files": [], "logs": []
		},
		{
			"id": "2", "kind": "upload", "title": "已结束任务", "detail": "detail",
			"args": ["u"], "uid": 123, "status": "done", "message": "完成",
			"startedAt": 1700000000000, "endedAt": 1700000010000, "files": [], "logs": []
		}
	]`
	if err := os.WriteFile(filepath.Join(dir, "gui_tasks.json"), []byte(records), 0o600); err != nil {
		t.Fatal(err)
	}

	m := NewTaskManager(quickScript(t, dir))
	m.restore()

	snaps := m.Snapshots()
	if len(snaps) != 2 {
		t.Fatalf("应恢复 2 条历史任务，实际 %d", len(snaps))
	}
	for _, s := range snaps {
		if s.ID == "1" && s.Status != StatusInterrupted {
			t.Errorf("未结束任务应恢复为 interrupted，实际 %s", s.Status)
		}
		if s.ID == "2" && s.Status != StatusDone {
			t.Errorf("已结束任务应保留 done，实际 %s", s.Status)
		}
	}

	// 序号应接续到历史最大值 2，新任务 ID 为 3
	nt, err := m.Add("download", "新任务", "detail", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if nt.ID != "3" {
		t.Errorf("序号应接续到 3，新任务 ID=%s", nt.ID)
	}
}
