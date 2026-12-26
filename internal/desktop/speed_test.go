package desktop

// SpeedTracker 单测：用假时钟逐点推进，验证速度 / ETA 口径。

import (
	"testing"
	"time"
)

// fakeClock 可变时钟，步进到指定时刻。
type fakeClock struct{ now time.Time }

func (f *fakeClock) Now() time.Time { return f.now }

func TestSpeedSinglePoint(t *testing.T) {
	c := &fakeClock{now: time.Unix(0, 0)}
	tr := NewSpeedTracker(time.Second, c.Now)
	tr.Record(100)
	if v := tr.InstantSpeed(); v != 0 {
		t.Fatalf("单点速度应为 0，实际 %v", v)
	}
}

func TestSpeedShortSpan(t *testing.T) {
	c := &fakeClock{now: time.Unix(0, 0)}
	tr := NewSpeedTracker(time.Second, c.Now)
	tr.Record(0)
	c.now = c.now.Add(500 * time.Millisecond)
	tr.Record(500)
	if v := tr.InstantSpeed(); v != 0 {
		t.Fatalf("跨度不足 1s 速度应为 0，实际 %v", v)
	}
}

func TestSpeedSteadyTransfer(t *testing.T) {
	c := &fakeClock{now: time.Unix(0, 0)}
	tr := NewSpeedTracker(2*time.Second, c.Now)
	tr.Record(0)
	c.now = c.now.Add(2 * time.Second)
	tr.Record(2000)

	if v := tr.InstantSpeed(); v != 1000 {
		t.Fatalf("速度应为 1000 B/s，实际 %v", v)
	}
	// 已传完：ETA 为 0。
	if e := tr.ETA(2000); e != 0 {
		t.Fatalf("已传完 ETA 应为 0，实际 %v", e)
	}
	// 剩 2000 字节、速度 1000，ETA 约 2 秒。
	if e := tr.ETA(4000); e <= 1.9 || e >= 2.1 {
		t.Fatalf("ETA 应约 2s，实际 %v", e)
	}
}

func TestSpeedStalledZero(t *testing.T) {
	c := &fakeClock{now: time.Unix(0, 0)}
	tr := NewSpeedTracker(2*time.Second, c.Now)
	tr.Record(1000)
	c.now = c.now.Add(2 * time.Second)
	tr.Record(1000) // 停滞：字节不涨
	if v := tr.InstantSpeed(); v != 0 {
		t.Fatalf("停滞速度应为 0，实际 %v", v)
	}
}

func TestSpeedBackwardsZero(t *testing.T) {
	c := &fakeClock{now: time.Unix(0, 0)}
	tr := NewSpeedTracker(2*time.Second, c.Now)
	tr.Record(2000)
	c.now = c.now.Add(2 * time.Second)
	tr.Record(1000) // 计数倒退
	if v := tr.InstantSpeed(); v != 0 {
		t.Fatalf("字节倒退速度应为 0，实际 %v", v)
	}
}

func TestSpeedWindowPrune(t *testing.T) {
	c := &fakeClock{now: time.Unix(0, 0)}
	tr := NewSpeedTracker(time.Second, c.Now)
	tr.Record(0)
	c.now = c.now.Add(2 * time.Second)
	tr.Record(1000) // 此时首点已超出 1s 窗口，应被裁剪
	tr.mu.Lock()
	n := len(tr.samples)
	tr.mu.Unlock()
	if n != 1 {
		t.Fatalf("窗口外旧点应被裁剪，实际剩余 %d 个采样点", n)
	}
}
