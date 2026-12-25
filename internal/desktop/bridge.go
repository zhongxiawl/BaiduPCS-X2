package desktop

// 本文件是新桌面版的传输层：把「前端 ↔ 后端」从 HTTP + SSE 换成就地消息桥。
//
// 为什么换：
//   - 旧版前端跑在 Edge/Chrome 的 --app 窗口里，所有调用都要走 127.0.0.1 上的
//     HTTP 服务：TCP 建连、令牌校验、JSON 往返、SSE 保活、30 秒超时兜底，
//     还要处理「端口占用 / 令牌泄漏 / DNS rebinding / 浏览器把 favicon 糊化」等
//     一系列只因为「借了别人的浏览器」才存在的问题。
//   - 新版窗口是自己创建的 HWND，WebView2 控件直接挂在窗口上，前后端同进程，
//     一次调用就是一次函数调用 + 一次 JSON 编解码，没有端口、没有令牌、没有超时。
//
// 协议（三件套，都是 JSON）：
//   请求  {"id":"1","method":"fs.ls","params":{...}}
//   响应  {"id":"1","ok":true,"data":...}        失败：{"id":"1","ok":false,"error":"..."}
//   事件  {"event":"task.update","data":{...}}   无 id，后端主动推送
//
// 平台无关：本文件不引用任何 Win32 符号，可在 Linux 上编译与单测；
// Windows 侧的投递实现见 shell_windows.go（WebView2 PostWebMessageAsJson）。

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"runtime/debug"
	"strings"
	"sync"
	"sync/atomic"
)

// Request 前端发起的调用
type Request struct {
	ID     string          `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params,omitempty"`
}

// Response 后端对某次请求的答复
type Response struct {
	ID    string `json:"id"`
	OK    bool   `json:"ok"`
	Data  any    `json:"data,omitempty"`
	Error string `json:"error,omitempty"`
}

// Event 后端主动推送（任务进度、状态变更等）
type Event struct {
	Event string `json:"event"`
	Data  any    `json:"data,omitempty"`
}

// Poster 把一段 JSON 文本投递到前端。
// Windows 实现为 WebView2 的 PostWebMessageAsJson；注意它必须在 UI 线程调用，
// 因此 Bridge 侧不直接持有 WebView 指针，而是由壳层包一层「切到 UI 线程」的闭包。
type Poster func(jsonText string)

// Handler 业务处理方法。params 为调用方给的原始 JSON（可能为空）。
type Handler func(ctx context.Context, params json.RawMessage) (any, error)

// Bridge 方法表 + 消息分发。并发安全，可被 UI 线程与后台 goroutine 同时使用。
type Bridge struct {
	mu       sync.RWMutex
	handlers map[string]Handler
	poster   Poster
	inflight atomic.Int64 // 正在执行的调用数（诊断用）
	total    atomic.Int64 // 累计处理调用数（诊断用）
}

// NewBridge 创建空桥；poster 可为 nil，之后再 SetPoster。
func NewBridge() *Bridge {
	return &Bridge{handlers: make(map[string]Handler)}
}

// SetPoster 注入前端投递实现（壳层初始化完成后调用）。
func (b *Bridge) SetPoster(p Poster) {
	b.mu.Lock()
	b.poster = p
	b.mu.Unlock()
}

// Register 注册一个方法。重复注册同一方法名会 panic——这类错误应该在启动时暴露，
// 而不是等用户点到某个按钮才发现某个功能被静默覆盖。
func (b *Bridge) Register(method string, h Handler) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if _, dup := b.handlers[method]; dup {
		panic("desktop: 方法重复注册: " + method)
	}
	b.handlers[method] = h
}

// Methods 返回已注册的方法名（按注册顺序不保证，供 /selfcheck 展示）。
func (b *Bridge) Methods() []string {
	b.mu.RLock()
	defer b.mu.RUnlock()
	out := make([]string, 0, len(b.handlers))
	for k := range b.handlers {
		out = append(out, k)
	}
	return out
}

// Emit 向后端→前端推送一个事件；未注入 poster 时静默丢弃（例如单元测试）。
func (b *Bridge) Emit(event string, data any) {
	b.mu.RLock()
	p := b.poster
	b.mu.RUnlock()
	if p == nil {
		return
	}
	raw, err := json.Marshal(Event{Event: event, Data: data})
	if err != nil {
		log.Printf("desktop: 事件序列化失败 %s: %v", event, err)
		return
	}
	p(string(raw))
}

// HandleRaw 处理一条来自前端的原始 JSON 文本（WebView2 的 WebMessageReceived 直接喂进来）。
// 解析失败时无法回 id，只能记为错误并返回；业务处理放到独立 goroutine，
// 避免长操作阻塞 UI 线程的消息泵。
func (b *Bridge) HandleRaw(raw string) {
	raw = unwrapJSONString(raw)
	var req Request
	if err := json.Unmarshal([]byte(raw), &req); err != nil {
		log.Printf("desktop: 收到无法解析的调用: %v", err)
		return
	}
	if req.ID == "" || req.Method == "" {
		log.Printf("desktop: 调用缺少 id 或 method: %s", truncate(raw, 200))
		return
	}
	b.mu.RLock()
	h := b.handlers[req.Method]
	p := b.poster
	b.mu.RUnlock()
	if h == nil {
		b.reply(p, Response{ID: req.ID, OK: false, Error: "未知方法: " + req.Method})
		return
	}

	b.inflight.Add(1)
	b.total.Add(1)
	go func() {
		defer b.inflight.Add(-1)
		// 单个 handler 的 panic 不允许带走整个进程：记录堆栈 + 回一条错误给前端。
		defer func() {
			if r := recover(); r != nil {
				log.Printf("desktop: 方法 %s panic: %v\n%s", req.Method, r, debug.Stack())
				b.reply(p, Response{ID: req.ID, OK: false, Error: fmt.Sprintf("内部错误: %v", r)})
			}
		}()
		data, err := h(context.Background(), req.Params)
		if err != nil {
			b.reply(p, Response{ID: req.ID, OK: false, Error: err.Error()})
			return
		}
		b.reply(p, Response{ID: req.ID, OK: true, Data: data})
	}()
}

// reply 统一回包；序列化失败时退回一条纯文本错误，保证前端不会永远等不到答复。
func (b *Bridge) reply(p Poster, resp Response) {
	if p == nil {
		return
	}
	raw, err := json.Marshal(resp)
	if err != nil {
		fallback, _ := json.Marshal(Response{ID: resp.ID, OK: false, Error: "响应序列化失败: " + err.Error()})
		p(string(fallback))
		return
	}
	p(string(raw))
}

// Params 把请求参数解成具体结构体；params 为空时返回「参数缺失」而不是零值，
// 避免调用方传空还能静默执行（例如删除接口少了路径就变成删当前目录）。
func Params[T any](raw json.RawMessage) (T, error) {
	var v T
	if len(raw) == 0 || string(raw) == "null" {
		return v, errors.New("缺少参数")
	}
	if err := json.Unmarshal(raw, &v); err != nil {
		return v, fmt.Errorf("参数格式错误: %v", err)
	}
	return v, nil
}

// Stats 桥的运行统计，供自检页展示。
func (b *Bridge) Stats() map[string]any {
	b.mu.RLock()
	n := len(b.handlers)
	b.mu.RUnlock()
	return map[string]any{
		"methods":  n,
		"total":    b.total.Load(),
		"inflight": b.inflight.Load(),
	}
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}

// unwrapJSONString 兼容「前端把 JSON 塞进字符串再 postMessage」的情况：
// 那样 GetWebMessageAsJson 返回的是 "{\"id\":...}"（被 JSON 编码过的字符串）。
// 多剥一层引号就能正常解析，避免因为前端写法不同导致整条链路静默失效。
func unwrapJSONString(raw string) string {
	t := strings.TrimSpace(raw)
	if len(t) < 2 || t[0] != '"' {
		return raw
	}
	var inner string
	if err := json.Unmarshal([]byte(t), &inner); err != nil {
		return raw
	}
	inner = strings.TrimSpace(inner)
	if strings.HasPrefix(inner, "{") {
		return inner
	}
	return raw
}
