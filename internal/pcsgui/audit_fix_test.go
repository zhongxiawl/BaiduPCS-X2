package pcsgui

// 本文件是 2026-12-26 全方位代码审计中修复项的回归测试。
// 每条测试对应审计报告里的一个缺陷编号，删掉任一修复都会让对应用例失败。

import (
	"bytes"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestAssetsNoDirListing 审计 A-10：/assets/ 不再输出目录文件清单。
// http.FileServer 对以 / 结尾且指向目录的请求会生成 HTML 列表，
// 修复后这类请求直接 404，避免把内嵌资源结构暴露给已持有令牌的页面脚本。
func TestAssetsNoDirListing(t *testing.T) {
	s := &Server{token: "smoketoken123456", stopCh: make(chan struct{})}
	h := s.routes()
	req := httptest.NewRequest(http.MethodGet, "/assets/?k=smoketoken123456", nil)
	req.Host = "127.0.0.1:18765"
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("/assets/ 目录请求 status=%d want 404（修复前会返回 200 文件清单）", rec.Code)
	}
	if contains(rec.Body.String(), "app.js") {
		t.Error("响应体仍包含资源文件名，目录列举未真正关闭")
	}
}

// TestUploadStageLargeFile 审计 A-2：大于内存阈值的文件也能正确暂存。
// 曾把 ParseMultipartForm 的内存阈值设成 512MB（文件全进内存）并把总超时压到 30 秒，
// 大文件拖拽必然失败；修复后阈值 8MB（其余落盘）、上传端点单独给长超时。
func TestUploadStageLargeFile(t *testing.T) {
	cfgDir := t.TempDir()
	// GetConfigDir 每次读环境变量，不缓存，直接指向临时目录即可隔离真实配置。
	t.Setenv("BAIDUPCS_GO_CONFIG_DIR", cfgDir)

	s := &Server{token: "smoketoken123456", stopCh: make(chan struct{})}
	h := s.routes()

	// 构造一个 12MB 的文件（大于 8MB 内存阈值，走临时文件分支）
	const size = 12 << 20
	payload := bytes.Repeat([]byte("X2"), size/2)

	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fw, err := mw.CreateFormFile("files", "big.bin")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fw.Write(payload); err != nil {
		t.Fatal(err)
	}
	if err := mw.Close(); err != nil {
		t.Fatal(err)
	}

	req := httptest.NewRequest(http.MethodPost, "/api/upload/stage", &buf)
	req.Host = "127.0.0.1:18765"
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("X-PCS-Token", "smoketoken123456")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("上传暂存 status=%d body=%s", rec.Code, rec.Body.String())
	}
	var out struct {
		OK   bool `json:"ok"`
		Data struct {
			Paths []string `json:"paths"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("响应不是合法 JSON: %v", err)
	}
	if !out.OK || len(out.Data.Paths) != 1 {
		t.Fatalf("暂存结果异常: %s", rec.Body.String())
	}
	st, err := os.Stat(out.Data.Paths[0])
	if err != nil {
		t.Fatalf("暂存文件不存在: %v", err)
	}
	if st.Size() != size {
		t.Fatalf("暂存文件大小=%d want %d", st.Size(), size)
	}
	// 暂存目录必须落在配置目录下的 gui_stage 内
	if !strings.Contains(filepath.ToSlash(out.Data.Paths[0]), "/gui_stage/") {
		t.Errorf("暂存路径未落在 gui_stage 下: %s", out.Data.Paths[0])
	}
	head := make([]byte, 8)
	f, err := os.Open(out.Data.Paths[0])
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.Read(head); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(head, payload[:8]) {
		t.Error("暂存文件内容与上传内容不一致")
	}
}

// TestCapOfUsesInjectedFunc 审计 A-5：并发上限走注入的快照函数，不再直读全局配置。
func TestCapOfUsesInjectedFunc(t *testing.T) {
	called := 0
	m := &TaskManager{capFn: func(kind string) int {
		called++
		if kind == "transfer" {
			return 7
		}
		return 2
	}}
	if got := m.capOf("transfer"); got != 7 {
		t.Fatalf("capOf(transfer)=%d want 7（注入函数未被使用）", got)
	}
	if got := m.capOf("download"); got != 2 {
		t.Fatalf("capOf(download)=%d want 2", got)
	}
	if called != 2 {
		t.Fatalf("注入函数调用次数=%d want 2（说明走了本地全局配置分支）", called)
	}
}

// TestRetryAllFailedDedup 审计 A-9：批量重试不会为「已有同标题任务在跑」的项再造一份。
func TestRetryAllFailedDedup(t *testing.T) {
	m := NewTaskManager("")
	m.mu.Lock()
	m.tasks = []*Task{
		{ID: "1", Kind: "download", Title: "重复项", Status: StatusFailed, Files: map[string]*FileProgress{}, mgr: m},
		{ID: "2", Kind: "download", Title: "重复项", Status: StatusPending, Files: map[string]*FileProgress{}, mgr: m},
	}
	m.mu.Unlock()

	before := len(m.Snapshots())
	m.RetryAllFailed()
	after := len(m.Snapshots())
	if after != before {
		t.Fatalf("批量重试后任务数 %d -> %d，去重失效（应保持 %d）", before, after, before)
	}
}
