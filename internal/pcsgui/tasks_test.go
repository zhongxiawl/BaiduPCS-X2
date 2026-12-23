//go:build !windows

package pcsgui

import (
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestTaskProgressAndCancel(t *testing.T) {
	dir := t.TempDir()
	script := filepath.Join(dir, "fake.sh")
	if err := os.WriteFile(script, []byte(`#!/bin/sh
printf '[0] 加入下载队列: /电影/大片.mkv\n'
printf '[0] 准备下载: /电影/大片.mkv\n'
i=0
while [ $i -lt 100 ]; do
  printf '\r[0] ↓ %s.00MB/100.00MB 2.00MB/s in 30s, left 25s ............' "$i"
  i=$((i+1)); sleep 0.1
done
`), 0o755); err != nil {
		t.Fatal(err)
	}
	m := NewTaskManager(script)
	task, err := m.Add("download", "下载 大片.mkv", "detail", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(1100 * time.Millisecond)
	s := m.Snapshots()[0]
	if s.Status != StatusRunning {
		t.Fatalf("want running, got %s", s.Status)
	}
	if len(s.Files) != 1 || s.Files[0].State != "running" || s.Files[0].Percent <= 0 {
		t.Fatalf("files=%+v", s.Files)
	}
	if s.Files[0].Speed != "2.00MB" || s.Files[0].Left != "25s" {
		t.Fatalf("speed/left=%+v", s.Files[0])
	}
	t.Logf("running: pct=%.1f file=%+v logs=%v", s.Percent, s.Files[0], s.Logs)

	task.Cancel()
	time.Sleep(900 * time.Millisecond)
	s = m.Snapshots()[0]
	if s.Status != StatusCanceled {
		t.Fatalf("want canceled, got %s msg=%s", s.Status, s.Message)
	}
	t.Logf("canceled: status=%s msg=%s files=%+v", s.Status, s.Message, s.Files)
}

// TestConsumeProgressLines 表驱动回归：固化原版 CLI 各类输出行的解析结果，
// 上游改文案或后续改正则时可直接回归，防止进度/状态静默失效。
func TestConsumeProgressLines(t *testing.T) {
	cases := []struct {
		name        string
		line        string
		wantState   string
		wantPercent float64
		wantDone    string
		wantSpeed   string
		wantLeft    string
	}{
		{
			name:        "progress",
			line:        "[0] ↓ 12.34MB/100.00MB 1.23MB/s in 30s, left 25s",
			wantState:   "running",
			wantPercent: 12.34,
			wantDone:    "12.34MB",
			wantSpeed:   "1.23MB",
			wantLeft:    "25s",
		},
		{name: "queue", line: "[1] 加入下载队列: /电影/大片.mkv", wantState: "pending"},
		{name: "prep", line: "[1] 准备下载: /电影/大片.mkv", wantState: "pending"},
		{
			name:        "done",
			line:        "[1] 下载完成, 保存位置: D:\\Downloads\\大片.mkv",
			wantState:   "done",
			wantPercent: 100,
		},
		{
			name:        "skipped",
			line:        "[1] 跳过已存在: /电影/大片.mkv",
			wantState:   "skipped",
			wantPercent: 100,
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			task := &Task{Files: make(map[string]*FileProgress), Status: StatusRunning}
			task.consume(c.line)
			if len(task.FileOrder) == 0 {
				t.Fatal("未记录到文件")
			}
			fp := task.Files[task.FileOrder[0]]
			if fp.State != c.wantState {
				t.Errorf("state=%q want %q", fp.State, c.wantState)
			}
			if c.wantPercent > 0 && math.Abs(fp.Percent-c.wantPercent) > 0.01 {
				t.Errorf("percent=%.2f want %.2f", fp.Percent, c.wantPercent)
			}
			if c.wantDone != "" && fp.Done != c.wantDone {
				t.Errorf("done=%q want %q", fp.Done, c.wantDone)
			}
			if c.wantSpeed != "" && fp.Speed != c.wantSpeed {
				t.Errorf("speed=%q want %q", fp.Speed, c.wantSpeed)
			}
			if c.wantLeft != "" && fp.Left != c.wantLeft {
				t.Errorf("left=%q want %q", fp.Left, c.wantLeft)
			}
		})
	}

	// 未知行应进入日志，而不是被丢弃
	task := &Task{Files: make(map[string]*FileProgress), Status: StatusRunning}
	task.consume("这是一行未识别的普通输出")
	if len(task.Logs) != 1 {
		t.Errorf("未知行应入日志，logs=%v", task.Logs)
	}
}
