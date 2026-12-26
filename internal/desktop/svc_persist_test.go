package desktop

// 任务历史持久化单测：纯本地 JSON 读写，Linux 上即可跑完，不依赖真机登录态。
// 配置目录用临时目录隔离，避免污染真实配置。

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/qjfoidnh/BaiduPCS-Go/internal/pcsconfig"
)

// withTempDataDir 把配置目录指到临时目录，返回清理函数。
func withTempDataDir(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv(pcsconfig.EnvConfigDir, dir)
}

// TestWriteReadJSONAtomic 原子写 JSON 后能原样读回。
func TestWriteReadJSONAtomic(t *testing.T) {
	withTempDataDir(t)
	type sample struct {
		Name string `json:"name"`
		N    int    `json:"n"`
	}
	in := sample{Name: "测试", N: 42}
	if err := writeJSONAtomic(taskHistoryFile, in); err != nil {
		t.Fatalf("原子写失败: %v", err)
	}
	var out sample
	if err := readJSONFile(taskHistoryFile, &out); err != nil {
		t.Fatalf("读回失败: %v", err)
	}
	if out != in {
		t.Fatalf("读回不一致: %+v != %+v", out, in)
	}
}

// TestTaskHistoryPersistAndReload 落盘后重新加载：终态保留，未完成任务标记中断。
func TestTaskHistoryPersistAndReload(t *testing.T) {
	withTempDataDir(t)

	m := NewTaskManager()
	done := m.Add("download", "文件A", "下载完成")
	done.finish(taskDone, "执行完成") // 终态

	// 第二个任务保持 running（模拟退出时仍在传输）。
	running := m.Add("upload", "文件B", "上传中")
	running.mu.Lock()
	running.Status = taskRunning
	running.mu.Unlock()

	m.Persist()

	// 新管理器模拟下次启动加载历史。
	m2 := NewTaskManager()
	m2.LoadHistory()

	snaps := m2.Snapshots()
	if len(snaps) != 2 {
		t.Fatalf("应恢复 2 条历史，实际 %d", len(snaps))
	}

	var gotDone, gotInterrupted *TaskSnapshot
	for i := range snaps {
		s := &snaps[i]
		switch s.Status {
		case taskDone:
			gotDone = s
		case taskInterrupted:
			gotInterrupted = s
		}
	}
	if gotDone == nil {
		t.Fatalf("终态任务应保留为 done，实际状态: %v", snaps)
	}
	if gotInterrupted == nil {
		t.Fatalf("running 任务应恢复为 interrupted，实际状态: %v", snaps)
	}
	if gotInterrupted.Title != "文件B" {
		t.Fatalf("中断任务标题对不上: %s", gotInterrupted.Title)
	}

	// seq 已跟随历史编号，新任务 ID 不应与历史冲突。
	next := m2.Add("download", "新任务", "")
	if parseTaskSeq(next.ID) <= parseTaskSeq(snaps[0].ID) {
		t.Fatalf("新任务编号应大于历史编号: %s vs %s", next.ID, snaps[0].ID)
	}
}

// TestLoadHistoryCorrupt 损坏的历史文件不阻塞启动，静默留空。
func TestLoadHistoryCorrupt(t *testing.T) {
	withTempDataDir(t)
	dir := os.Getenv(pcsconfig.EnvConfigDir)
	path := filepath.Join(dir, taskHistoryFile)
	if err := os.WriteFile(path, []byte("{坏 JSON"), 0o644); err != nil {
		t.Fatalf("写损坏文件失败: %v", err)
	}

	m := NewTaskManager()
	m.LoadHistory() // 不应 panic、不应返回错误
	if n := len(m.Snapshots()); n != 0 {
		t.Fatalf("损坏文件应恢复 0 条，实际 %d", n)
	}
}
