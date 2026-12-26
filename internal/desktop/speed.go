package desktop

// 速度 / ETA 滑动窗口计算（P4 算法单元，纯函数 + 可注入时钟）。
//
// 口径对应方案 3.3「速度 / ETA 计算」：
//   - 用累计字节快照 + 时间戳做差分，不依赖单次上报的瞬时速度（避免抖动横跳）；
//   - 分子分母取自同一对时间点（窗口起点 → 最新点）；
//   - 两点跨度不足 1 秒宁可报 0，样本太稀疏时不硬算；
//   - 停滞时也要照常记录采样点（空闲时间进窗口），字节没涨不会被误判成高速；
//   - 字节增量用饱和减法，防止计数回绕把零字节失败当成有进展。
//
// 本类型不做 goroutine 定时采样：由调用方（后续任务进度解析）按节拍喂累计字节，
// 这里只负责窗口维护与差分，便于在单测里用假时钟逐点推进。

import (
	"sync"
	"time"
)

// speedMinSpan 速度计算的最小有效时间跨度；不足 1 秒不报速度。
const speedMinSpan = time.Second

// speedSample 一个累计字节采样点。
type speedSample struct {
	at    time.Time
	bytes int64
}

// SpeedTracker 保留最近一个滑动窗口内的采样点，据此估算瞬时速度与 ETA。
type SpeedTracker struct {
	mu      sync.Mutex
	samples []speedSample
	window  time.Duration // 滑动窗口时长
	clock   func() time.Time
}

// NewSpeedTracker 创建追踪器。window 为滑动窗口时长（<=0 时取 2s 默认值）；
// clock 为取时钟函数（传 nil 用 time.Now），单测可注入假时钟。
func NewSpeedTracker(window time.Duration, clock func() time.Time) *SpeedTracker {
	if window <= 0 {
		window = 2 * time.Second
	}
	if clock == nil {
		clock = time.Now
	}
	return &SpeedTracker{window: window, clock: clock}
}

// Record 记录当前累计字节（调用方按节拍喂入；字节不涨也要记，保证停滞进窗口）。
func (s *SpeedTracker) Record(bytes int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.clock()
	s.samples = append(s.samples, speedSample{at: now, bytes: bytes})
	s.pruneLocked(now)
}

// pruneLocked 清掉窗口之外的旧采样点（调用方持锁）。
func (s *SpeedTracker) pruneLocked(now time.Time) {
	cutoff := now.Add(-s.window)
	i := 0
	for i < len(s.samples) && s.samples[i].at.Before(cutoff) {
		i++
	}
	if i > 0 {
		s.samples = append(s.samples[:0], s.samples[i:]...)
	}
}

// InstantSpeed 返回窗口内瞬时速度（字节/秒）。无法有效估算时返回 0。
func (s *SpeedTracker) InstantSpeed() float64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := len(s.samples)
	if n < 2 {
		return 0
	}
	base := s.samples[0]
	latest := s.samples[n-1]
	span := latest.at.Sub(base.at)
	if span < speedMinSpan {
		return 0
	}
	// 饱和减法：最新字节小于起点视为计数倒退，不据此算速度。
	if latest.bytes < base.bytes {
		return 0
	}
	delta := latest.bytes - base.bytes
	return float64(delta) / span.Seconds()
}

// ETA 估算剩余时间（秒）。进度未知（速度为 0、已传完或总量非法）时返回 0。
// 入参 total 为文件总字节，latest 取窗口内最新累计字节。
func (s *SpeedTracker) ETA(total int64) float64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	if total <= 0 || len(s.samples) == 0 {
		return 0
	}
	latest := s.samples[len(s.samples)-1]
	remain := total - latest.bytes
	if remain <= 0 {
		return 0
	}
	speed := s.instantSpeedLocked()
	if speed <= 0 {
		return 0
	}
	return float64(remain) / speed
}

// instantSpeedLocked 同 InstantSpeed，调用方持锁。
func (s *SpeedTracker) instantSpeedLocked() float64 {
	n := len(s.samples)
	if n < 2 {
		return 0
	}
	base := s.samples[0]
	latest := s.samples[n-1]
	span := latest.at.Sub(base.at)
	if span < speedMinSpan || latest.bytes < base.bytes {
		return 0
	}
	return float64(latest.bytes-base.bytes) / span.Seconds()
}
