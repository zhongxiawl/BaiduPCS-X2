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

	"github.com/qjfoidnh/BaiduPCS-Go/baidupcs"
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
	want := []string{
		"app.info", "account.state", "account.quota", "account.profile",
		"fs.ls", "fs.meta", "fs.search", "fs.recurse", "fs.direct-link",
		"fs.mkdir", "fs.remove", "fs.rename", "fs.move", "fs.copy",
		"task.list", "task.stats", "task.cancel", "task.remove", "task.clear",
		"task.download", "task.upload",
		"dialog.pick-files", "dialog.pick-folder",
		"shell.open-folder",
		"recycle.list", "recycle.restore", "recycle.delete", "recycle.clear",
		"offline.list", "offline.add", "offline.cancel", "offline.delete", "offline.clear",
		"share.create", "share.list", "share.cancel",
		"share.parse", "share.transfer",
		"log.tail", "selfcheck",
	}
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

// TestSortEntriesDirFirst 目录优先、同类按名字字典序
func TestSortEntriesDirFirst(t *testing.T) {
	list := []lsEntry{
		{Name: "b.txt", IsDir: false},
		{Name: "c", IsDir: true},
		{Name: "a", IsDir: true},
	}
	sortEntries(list)
	if !list[0].IsDir || list[0].Name != "a" {
		t.Fatalf("目录应靠前且按名排序: %+v", list)
	}
	if !list[1].IsDir || list[1].Name != "c" {
		t.Fatalf("目录顺序不对: %+v", list)
	}
	if list[2].IsDir {
		t.Fatalf("文件应排在最后: %+v", list)
	}
}

// TestToEntryPrefersPath 条目路径优先取上游返回的完整 Path，缺失时按目录拼接
func TestToEntryPrefersPath(t *testing.T) {
	f := &baidupcs.FileDirectory{Filename: "x.txt", Path: "/a/x.txt", Size: 10, Mtime: 1, FsID: 9, Isdir: false}
	e := toEntry(f, "/a")
	if e.Path != "/a/x.txt" {
		t.Fatalf("应取上游 Path: %+v", e)
	}
	f2 := &baidupcs.FileDirectory{Filename: "y", Isdir: true}
	e2 := toEntry(f2, "/a")
	if e2.Path != "/a/y" {
		t.Fatalf("缺 Path 时按目录拼接: %+v", e2)
	}
	if e2.SizeText != "-" {
		t.Fatalf("目录大小占位应为 -: %+v", e2)
	}
}

// TestFsSearchNeedsKeyword 搜索关键字为空必须报错，不能空搜全盘
func TestFsSearchNeedsKeyword(t *testing.T) {
	_, err := fsSearch(context.Background(), json.RawMessage(`{"keyword":"  "}`))
	if err == nil || !strings.Contains(err.Error(), "关键字") {
		t.Fatalf("空关键字应报错: %v", err)
	}
}

// TestFsSearchNeedsLogin 未登录搜索要给出可读提示
func TestFsSearchNeedsLogin(t *testing.T) {
	_, err := fsSearch(context.Background(), json.RawMessage(`{"keyword":"movie"}`))
	if err == nil || !strings.Contains(err.Error(), "登录") {
		t.Fatalf("未登录应报错: %v", err)
	}
}

// TestTaskManagerFlow 任务入队→取消→清理的完整流程（用独立管理器，不碰全局单例）
func TestTaskManagerFlow(t *testing.T) {
	m := NewTaskManager()
	a := m.Add("download", "电影.zip", "/a/电影.zip")
	b := m.Add("upload", "照片", "/b/照片")

	if len(m.Snapshots()) != 2 {
		t.Fatalf("入队后应有 2 个任务: %+v", m.Snapshots())
	}
	if a.Status != taskPending {
		t.Fatalf("新任务应为 pending: %+v", a)
	}

	// 取消 a
	if err := m.Cancel(a.ID); err != nil {
		t.Fatalf("取消失败: %v", err)
	}
	if a.Status != taskCanceled {
		t.Fatalf("取消后状态应为 canceled: %+v", a)
	}
	// 重复取消已结束任务不报错
	if err := m.Cancel(a.ID); err != nil {
		t.Fatalf("重复取消不应报错: %v", err)
	}

	// 统计：1 取消 1 等待
	st := m.Stats()
	if st["byStatus"].(map[string]int)["canceled"] != 1 || st["byStatus"].(map[string]int)["pending"] != 1 {
		t.Fatalf("统计对不上: %+v", st)
	}

	// 移除 b
	if err := m.Remove(b.ID); err != nil {
		t.Fatalf("移除失败: %v", err)
	}
	if len(m.Snapshots()) != 1 {
		t.Fatalf("移除后应剩 1 个: %+v", m.Snapshots())
	}
	if err := m.Remove("nope"); err == nil {
		t.Fatal("移除不存在的任务应报错")
	}

	// 清理已结束任务（a 已取消）
	if n := m.ClearFinished(); n != 1 {
		t.Fatalf("应清理 1 个已结束任务，实际 %d", n)
	}
	if len(m.Snapshots()) != 0 {
		t.Fatalf("清理后应为空: %+v", m.Snapshots())
	}
}

// TestFsRemoveNeedsLogin 未登录删除要给出可读提示
func TestFsRemoveNeedsLogin(t *testing.T) {
	_, err := fsRemove(context.Background(), json.RawMessage(`{"paths":["/a.txt"]}`))
	if err == nil || !strings.Contains(err.Error(), "登录") {
		t.Fatalf("未登录应报错: %v", err)
	}
}

// TestFsRenameInvalidName 新名称含斜杠必须被拦下
func TestFsRenameInvalidName(t *testing.T) {
	// 未登录前先走参数校验：空名、含 /\ 都应在登录校验之前报错
	_, err := fsRename(context.Background(), json.RawMessage(`{"path":"/a/b.txt","newName":"x/y.txt"}`))
	if err == nil || !strings.Contains(err.Error(), "名称无效") {
		t.Fatalf("含斜杠的新名应报错: %v", err)
	}
}

// TestTaskDownloadRejectsEmpty 下载未选文件必须报错
func TestTaskDownloadRejectsEmpty(t *testing.T) {
	_, err := taskDownload(context.Background(), json.RawMessage(`{"paths":[]}`))
	if err == nil || !strings.Contains(err.Error(), "请选择") {
		t.Fatalf("空下载列表应报错: %v", err)
	}
}

// TestTaskDownloadRejectsRoot 不能直接下载根目录
func TestTaskDownloadRejectsRoot(t *testing.T) {
	_, err := taskDownload(context.Background(), json.RawMessage(`{"paths":["/"]}`))
	if err == nil || !strings.Contains(err.Error(), "根目录") {
		t.Fatalf("下载根目录应报错: %v", err)
	}
}

// TestTaskUploadRejectsEmpty 上传未选本地路径必须报错
func TestTaskUploadRejectsEmpty(t *testing.T) {
	_, err := taskUpload(context.Background(), json.RawMessage(`{"localPaths":[],"targetDir":"/"}`))
	if err == nil || !strings.Contains(err.Error(), "本地文件") {
		t.Fatalf("空上传列表应报错: %v", err)
	}
}

// TestDetectFailure 命中失败特征与正常行不命中
func TestDetectFailure(t *testing.T) {
	if m := detectFailure([]string{"[0] 提示", "未登录，请先登录"}); m == "" {
		t.Fatal("未登录应被识别为失败")
	}
	if m := detectFailure([]string{"下载结束, 时间: 0s, 数据总量: 0B", "上传文件成功, 保存到网盘路径: /a"}); m != "" {
		t.Fatalf("正常完成行不应判失败: %q", m)
	}
	if m := detectFailure([]string{"正在重试, 跳过秒传失败"}); m != "" {
		t.Fatalf("重试/跳过行不应判失败: %q", m)
	}
}

// TestShellOpenFolderRejectsEmpty 打开目录路径为空必须报错
func TestShellOpenFolderRejectsEmpty(t *testing.T) {
	_, err := shellOpenFolder(context.Background(), json.RawMessage(`{"path":"  "}`))
	if err == nil || !strings.Contains(err.Error(), "路径为空") {
		t.Fatalf("空目录路径应报错: %v", err)
	}
}

// TestRecycleDecodeIDs 空 ID 列表必须报错
func TestRecycleDecodeIDs(t *testing.T) {
	if _, err := decodeRecycleIDs(json.RawMessage(`{"ids":[]}`)); err == nil || !strings.Contains(err.Error(), "未选择") {
		t.Fatalf("空 ID 列表应报错: %v", err)
	}
	ids, err := decodeRecycleIDs(json.RawMessage(`{"ids":[12,34]}`))
	if err != nil || len(ids) != 2 {
		t.Fatalf("ID 解析失败: %v %v", ids, err)
	}
}

// TestLeftTimeText 剩余时间格式化
func TestLeftTimeText(t *testing.T) {
	cases := map[int]string{90000: "1 天", 4000: "1 小时", 90: "1 分钟", 0: "", -1: ""}
	for sec, want := range cases {
		if got := leftTimeText(sec); got != want {
			t.Errorf("leftTimeText(%d) = %q, want %q", sec, got, want)
		}
	}
}

// TestRecycleClearNeedsConfirm 未确认不能清空回收站
func TestRecycleClearNeedsConfirm(t *testing.T) {
	_, err := recycleClear(context.Background(), json.RawMessage(`{"confirm":false}`))
	if err == nil || !strings.Contains(err.Error(), "不可恢复") {
		t.Fatalf("未确认清空应报错: %v", err)
	}
}
