package pcsgui

import (
	"encoding/json"
	"sync"
)

// 本文件实现极简的 SSE 事件发布/订阅总线（P1-1）。
//
// 背景：早期版本 /api/events 只每 10 秒发一个注释行保活，任务进度、配额、账号等
// 变更全靠前端各自定时轮询。这里在后端维护一个进程内总线：状态机 / 登录 / 配额等
// 变更点 Publish 一条事件；每条 SSE 长连接订阅一份只读通道，事件序列化成
// `event: <名称>` + `data: <JSON>` 推给前端。前端收到事件后按需刷新对应页面，
// 原有定时轮询保留为兜底（总线异常 / 事件丢失时不影响功能）。
//
// 总线只做扇出，不缓冲：订阅者通道容量为 16，写不进去就丢弃（界面刷新由轮询兜底）。

// sseEvent 一条待推送事件。
type sseEvent struct {
	Name string // 事件名：task / state / quota / clip
	Data any    // 载荷，可空
}

type eventBus struct {
	mu   sync.Mutex
	subs map[chan sseEvent]struct{}
}

func newEventBus() *eventBus {
	return &eventBus{subs: make(map[chan sseEvent]struct{})}
}

// subscribe 注册一条订阅通道；调用方在连接断开后必须调用 unsubscribe 释放。
func (b *eventBus) subscribe() chan sseEvent {
	ch := make(chan sseEvent, 16)
	b.mu.Lock()
	b.subs[ch] = struct{}{}
	b.mu.Unlock()
	return ch
}

func (b *eventBus) unsubscribe(ch chan sseEvent) {
	b.mu.Lock()
	delete(b.subs, ch)
	b.mu.Unlock()
	close(ch)
}

// publish 向所有订阅者扇出事件；通道满则丢弃，不阻塞发布方。
func (b *eventBus) publish(name string, data any) {
	if b == nil {
		return
	}
	ev := sseEvent{Name: name, Data: data}
	b.mu.Lock()
	subs := make([]chan sseEvent, 0, len(b.subs))
	for ch := range b.subs {
		subs = append(subs, ch)
	}
	b.mu.Unlock()
	for _, ch := range subs {
		select {
		case ch <- ev:
		default: // 订阅者忙：丢弃该事件，轮询兜底
		}
	}
}

// encodeEvent 把事件编码成 SSE 文本帧（含结尾空行）。
func (ev sseEvent) encode() []byte {
	payload, _ := json.Marshal(ev.Data)
	out := "event: " + ev.Name + "\n"
	if string(payload) != "null" {
		out += "data: " + string(payload) + "\n"
	}
	return []byte(out + "\n")
}
