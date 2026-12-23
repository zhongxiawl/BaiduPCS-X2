package pcsgui

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}

// TestRoutesAuth 冒烟：页面 / API / 静态资源的令牌校验与安全响应头。
func TestRoutesAuth(t *testing.T) {
	s := &Server{token: "smoketoken123456", stopCh: make(chan struct{})}
	h := s.routes()

	newReq := func(method, target string) *http.Request {
		req := httptest.NewRequest(method, target, nil)
		req.Host = "127.0.0.1:18765" // 通过本机 Host 白名单
		return req
	}

	// 1. 页面带正确令牌：200，且资源 URL 已带 k
	req := newReq(http.MethodGet, "/?k=smoketoken123456")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("page status=%d", rec.Code)
	}
	body := rec.Body.String()
	if !contains(body, "/assets/app.js?k=smoketoken123456") {
		t.Error("页面未给静态资源注入令牌参数")
	}
	if got := rec.Header().Get("X-Frame-Options"); got != "DENY" {
		t.Errorf("X-Frame-Options=%q", got)
	}
	if got := rec.Header().Get("Content-Security-Policy"); got == "" {
		t.Error("缺少 CSP 响应头")
	}

	// 2. 静态资源不带令牌：404
	req = newReq(http.MethodGet, "/assets/app.css")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Errorf("assets 无令牌 status=%d want 404", rec.Code)
	}

	// 3. 静态资源带令牌：200
	req = newReq(http.MethodGet, "/assets/app.css?k=smoketoken123456")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Errorf("assets 带令牌 status=%d", rec.Code)
	}

	// 4. API 不带令牌：401
	req = newReq(http.MethodGet, "/api/ping")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("api 无令牌 status=%d want 401", rec.Code)
	}

	// 5. API 带正确令牌头：200
	req = newReq(http.MethodGet, "/api/ping")
	req.Header.Set("X-PCS-Token", "smoketoken123456")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Errorf("api 带令牌 status=%d", rec.Code)
	}

	// 6. 非本机 Host：403
	req = newReq(http.MethodGet, "/api/ping")
	req.Host = "evil.example.com"
	req.Header.Set("X-PCS-Token", "smoketoken123456")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Errorf("rebinding host status=%d want 403", rec.Code)
	}
}

// TestRoutesSessionCookie 令牌会话化：页面合法打开种 Cookie；仅 Cookie 可鉴权；错误 Cookie 被拒。
func TestRoutesSessionCookie(t *testing.T) {
	s := &Server{token: "smoketoken123456", stopCh: make(chan struct{})}
	h := s.routes()

	newReq := func(target string) *http.Request {
		req := httptest.NewRequest(http.MethodGet, target, nil)
		req.Host = "127.0.0.1:18765"
		return req
	}

	// 1. 页面带正确令牌：200，且种入 httpOnly + SameSite=Strict 的会话 Cookie。
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, newReq("/?k=smoketoken123456"))
	if rec.Code != http.StatusOK {
		t.Fatalf("page status=%d", rec.Code)
	}
	setCookie := rec.Header().Get("Set-Cookie")
	if !strings.Contains(setCookie, "pcs_token=smoketoken123456") {
		t.Errorf("会话 Cookie 未种入: %q", setCookie)
	}
	if !strings.Contains(setCookie, "HttpOnly") {
		t.Error("会话 Cookie 缺少 HttpOnly")
	}
	if !strings.Contains(setCookie, "SameSite=Strict") {
		t.Error("会话 Cookie 缺少 SameSite=Strict")
	}

	// 2. 仅携带合法 Cookie（无令牌头 / 查询串）访问 API：200。
	req := newReq("/api/ping")
	req.AddCookie(&http.Cookie{Name: "pcs_token", Value: "smoketoken123456"})
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Errorf("仅 Cookie 鉴权 status=%d want 200", rec.Code)
	}

	// 3. 错误 Cookie：401。
	req = newReq("/api/ping")
	req.AddCookie(&http.Cookie{Name: "pcs_token", Value: "wrong-token"})
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("错误 Cookie status=%d want 401", rec.Code)
	}
}
