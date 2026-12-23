//go:build !windows

package pcsgui

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

// 临时集成测试：用本机 chromium 验证 CDP 取 Cookie 的完整链路。
func TestCDPCookiesRoundTrip(t *testing.T) {
	bin, err := exec.LookPath("chromium")
	if err != nil {
		bin, _ = exec.LookPath("chromium-browser")
	}
	if bin == "" {
		t.Skip("未找到 chromium，跳过 CDP 集成测试")
	}
	port, err := freePort()
	if err != nil {
		t.Fatal(err)
	}
	profile, _ := os.MkdirTemp("", "cdp-profile-")
	defer os.RemoveAll(profile)

	cmd := exec.Command(bin,
		"--headless=new",
		"--remote-debugging-port="+strconv.Itoa(port),
		"--user-data-dir="+profile,
		"--no-first-run", "--no-default-browser-check",
		"about:blank",
	)
	cmd.Dir = filepath.Dir(bin)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cmd.Process.Kill() }()

	wsURL, err := cdpPageWS(port, 12*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	ws, err := dialCDP(wsURL, 8*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer ws.Close()
	if _, err := ws.call("Network.enable", nil); err != nil {
		t.Fatal(err)
	}

	setCookie := func(name, value, domain string) {
		_, err := ws.call("Network.setCookie", map[string]any{
			"name": name, "value": value, "domain": domain, "path": "/",
			"httpOnly": false, "secure": false,
		})
		if err != nil {
			t.Fatalf("setCookie %s: %v", name, err)
		}
	}
	setCookie("BDUSS", "TESTBDUSS123", ".baidu.com")
	setCookie("STOKEN", "TESTSTOKEN456", ".baidu.com")
	setCookie("BAIDUID", "ABCD", ".baidu.com")
	setCookie("OTHER", "should-not-appear", ".google.com")

	cookies, err := ws.Cookies()
	if err != nil {
		t.Fatal(err)
	}
	bduss, stoken, header := extractBaiduCookies(cookies)
	if bduss != "TESTBDUSS123" {
		t.Errorf("BDUSS 提取错误: %q", bduss)
	}
	if stoken != "TESTSTOKEN456" {
		t.Errorf("STOKEN 提取错误: %q", stoken)
	}
	if !contains(header, "BAIDUID=ABCD") {
		t.Errorf("Cookie 头缺少 BAIDUID: %q", header)
	}
	if contains(header, "google") || contains(header, "OTHER") {
		t.Errorf("Cookie 头混入非百度域名: %q", header)
	}
	t.Logf("cookie header: %s", header)
}
