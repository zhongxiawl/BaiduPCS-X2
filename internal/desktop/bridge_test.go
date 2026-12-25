package desktop

// 桥协议单测。桥是平台无关的，所以这些用例在 Linux 上就能跑完，
// 不需要 Windows 机器：协议错了会在这里先报，而不是等用户双击 exe。

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"
)

// collect 收集一段时间内投递到前端的 JSON 文本。
type collect struct {
	mu   sync.Mutex
	msgs []string
}

func (c *collect) poster() Poster {
	return func(js string) {
		c.mu.Lock()
		c.msgs = append(c.msgs, js)
		c.mu.Unlock()
	}
}

func (c *collect) wait(t *testing.T, n int) []string {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		c.mu.Lock()
		if len(c.msgs) >= n {
			out := append([]string(nil), c.msgs...)
			c.mu.Unlock()
			return out
		}
		c.mu.Unlock()
		time.Sleep(5 * time.Millisecond)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	t.Fatalf("等待 %d 条消息超时，实际 %d 条: %v", n, len(c.msgs), c.msgs)
	return nil
}

// TestBridgeDispatch 正常调用：data 原样回给前端，ok 为 true
func TestBridgeDispatch(t *testing.T) {
	b := NewBridge()
	c := &collect{}
	b.SetPoster(c.poster())
	b.Register("echo", func(_ context.Context, p json.RawMessage) (any, error) {
		var in struct {
			Text string `json:"text"`
		}
		v, err := Params[struct {
			Text string `json:"text"`
		}](p)
		if err != nil {
			return nil, err
		}
		in = v
		return map[string]string{"echo": in.Text}, nil
	})

	b.HandleRaw(`{"id":"1","method":"echo","params":{"text":"你好"}}`)
	msgs := c.wait(t, 1)

	var resp Response
	if err := json.Unmarshal([]byte(msgs[0]), &resp); err != nil {
		t.Fatalf("响应不是合法 JSON: %v", err)
	}
	if resp.ID != "1" || !resp.OK {
		t.Fatalf("响应对不上: %+v", resp)
	}
	data, _ := json.Marshal(resp.Data)
	if !strings.Contains(string(data), "你好") {
		t.Fatalf("回传数据丢了: %s", data)
	}
}

// TestBridgeUnknownMethod 未知方法必须回错误，而不是静默丢弃
func TestBridgeUnknownMethod(t *testing.T) {
	b := NewBridge()
	c := &collect{}
	b.SetPoster(c.poster())

	b.HandleRaw(`{"id":"9","method":"nope"}`)
	msgs := c.wait(t, 1)

	var resp Response
	json.Unmarshal([]byte(msgs[0]), &resp)
	if resp.OK || !strings.Contains(resp.Error, "未知方法") {
		t.Fatalf("未知方法应当报错: %+v", resp)
	}
}

// TestBridgePanicRecovered 单个 handler panic 不能带走进程，且要回错误
func TestBridgePanicRecovered(t *testing.T) {
	b := NewBridge()
	c := &collect{}
	b.SetPoster(c.poster())
	b.Register("boom", func(context.Context, json.RawMessage) (any, error) {
		panic("炸了")
	})

	b.HandleRaw(`{"id":"2","method":"boom"}`)
	msgs := c.wait(t, 1)

	var resp Response
	json.Unmarshal([]byte(msgs[0]), &resp)
	if resp.OK || !strings.Contains(resp.Error, "内部错误") {
		t.Fatalf("panic 应当被兜成错误响应: %+v", resp)
	}
}

// TestBridgeBadJSON 无法解析的输入既不能崩，也不能回包（没有 id 可回）
func TestBridgeBadJSON(t *testing.T) {
	b := NewBridge()
	c := &collect{}
	b.SetPoster(c.poster())

	b.HandleRaw("这不是 JSON")
	b.HandleRaw(`{"method":"x"}`) // 缺 id
	time.Sleep(60 * time.Millisecond)

	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.msgs) != 0 {
		t.Fatalf("坏输入不应产生回包，实际: %v", c.msgs)
	}
}

// TestBridgeDupRegister 重复注册同一方法必须立刻炸，避免功能被静默覆盖
func TestBridgeDupRegister(t *testing.T) {
	b := NewBridge()
	h := func(context.Context, json.RawMessage) (any, error) { return nil, nil }
	b.Register("dup", h)
	defer func() {
		if recover() == nil {
			t.Fatal("重复注册应当 panic")
		}
	}()
	b.Register("dup", h)
}

// TestParamsMissing 空参数必须报「缺少参数」，不能悄悄用零值执行
func TestParamsMissing(t *testing.T) {
	if _, err := Params[struct{ A string }](nil); err == nil {
		t.Fatal("空参数应当报错")
	}
	if _, err := Params[struct{ A string }](json.RawMessage("null")); err == nil {
		t.Fatal("null 参数应当报错")
	}
}

// TestEmitWithoutPoster 没接前端时推事件要静默丢弃，不能 panic
func TestEmitWithoutPoster(t *testing.T) {
	b := NewBridge()
	b.Emit("tick", map[string]int{"n": 1})
}

// TestEmitEvent 事件格式：带 event 字段、不带 id
func TestEmitEvent(t *testing.T) {
	b := NewBridge()
	c := &collect{}
	b.SetPoster(c.poster())
	b.Emit("task.update", map[string]any{"id": 7})

	msgs := c.wait(t, 1)
	var ev Event
	if err := json.Unmarshal([]byte(msgs[0]), &ev); err != nil {
		t.Fatalf("事件不是合法 JSON: %v", err)
	}
	if ev.Event != "task.update" {
		t.Fatalf("事件名不对: %+v", ev)
	}
	if strings.Contains(msgs[0], `"id":"`) {
		t.Fatalf("事件不应带请求 id: %s", msgs[0])
	}
}

// TestCleanRemotePath 网盘路径归一化
func TestCleanRemotePath(t *testing.T) {
	cases := map[string]string{
		"":          "/",
		"  ":        "/",
		"a/b":       "/a/b",
		"/a/b/../c": "/a/c",
		`\我的转存\电影\`: "/我的转存/电影",
		"/":         "/",
		"///":       "/",
		"/a//b":     "/a/b",
	}
	for in, want := range cases {
		if got := cleanRemotePath(in); got != want {
			t.Errorf("cleanRemotePath(%q) = %q，期望 %q", in, got, want)
		}
	}
}

// TestRegisterAllMethods 业务方法表必须齐全（少一个前端就会「点了没反应」）
func TestRegisterAllMethods(t *testing.T) {
	b := NewBridge()
	RegisterAll(b)
	want := []string{"app.info", "account.state", "account.quota", "fs.ls", "log.tail", "selfcheck"}
	got := b.Methods()
	set := map[string]bool{}
	for _, m := range got {
		set[m] = true
	}
	for _, w := range want {
		if !set[w] {
			t.Fatalf("方法 %s 未注册，实际: %v", w, got)
		}
	}
}

// TestFsListNeedsLogin 未登录时列目录要给出可读提示，而不是空列表
func TestFsListNeedsLogin(t *testing.T) {
	_, err := fsList(context.Background(), json.RawMessage(`{"path":"/"}`))
	if err == nil {
		t.Fatal("未登录调用 fs.ls 应当报错")
	}
	if !strings.Contains(err.Error(), "登录") {
		t.Fatalf("错误信息应当提示登录: %v", err)
	}
}

// TestParamsBadType 类型不对要报「参数格式错误」，不能让前端拿到空响应
func TestParamsBadType(t *testing.T) {
	_, err := Params[struct {
		N int `json:"n"`
	}](json.RawMessage(`{"n":"abc"}`))
	if err == nil || !strings.Contains(err.Error(), "参数格式错误") {
		t.Fatalf("类型错误应当被拦下: %v", err)
	}
	_ = errors.New("")
}

// TestBridgeStringWrappedCall 前端如果用 postMessage(JSON.stringify(...)) 传字符串，
// 宿主拿到的会是 "{\"id\":...}"，必须照样能解析——否则整条链路会静默失效。
func TestBridgeStringWrappedCall(t *testing.T) {
	b := NewBridge()
	c := &collect{}
	b.SetPoster(c.poster())
	b.Register("ping", func(context.Context, json.RawMessage) (any, error) {
		return map[string]string{"pong": "1"}, nil
	})

	wrapped, _ := json.Marshal(`{"id":"7","method":"ping"}`)
	b.HandleRaw(string(wrapped))

	msgs := c.wait(t, 1)
	var resp Response
	if err := json.Unmarshal([]byte(msgs[0]), &resp); err != nil {
		t.Fatalf("响应非法: %v", err)
	}
	if resp.ID != "7" || !resp.OK {
		t.Fatalf("多包一层字符串时应照常执行: %+v", resp)
	}
}
