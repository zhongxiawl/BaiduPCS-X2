package pcsgui

import (
	"net/http"
	"os/exec"
	"path/filepath"
	"sync"
	"time"

	"github.com/qjfoidnh/BaiduPCS-Go/internal/pcsconfig"
)

// 浏览器自动登录流程：
//  1. 启动一个带 CDP 远程调试端口的独立浏览器实例（独立 profile，不碰用户日常浏览器），
//     打开 pan.baidu.com；
//  2. 通过 CDP 轮询浏览器 Cookie，一旦检测到百度域名的 BDUSS，就按手动登录同样的
//     方式写入本机配置；
//  3. 窗口被提前关闭、用户取消或超时（10 分钟）时结束流程。

type loginAuto struct {
	mu      sync.Mutex
	status  string // waiting | done | failed | canceled | idle
	msg     string
	cancel  chan struct{}
	cmdExit chan struct{}
	cmd     *exec.Cmd
	ws      *cdpClient
}

func (la *loginAuto) statusText() string {
	la.mu.Lock()
	defer la.mu.Unlock()
	return la.status
}

func (la *loginAuto) setStatus(status, msg string) {
	la.mu.Lock()
	la.status = status
	la.msg = msg
	la.mu.Unlock()
}

func (la *loginAuto) snapshot() map[string]any {
	la.mu.Lock()
	defer la.mu.Unlock()
	return map[string]any{"status": la.status, "msg": la.msg}
}

func (la *loginAuto) cancelNow() {
	select {
	case <-la.cancel:
	default:
		close(la.cancel)
	}
}

// close 关闭调试连接并结束浏览器子进程
func (la *loginAuto) close() {
	if la.ws != nil {
		_ = la.ws.Close()
	}
	if la.cmd != nil && la.cmd.Process != nil {
		killProcessTree(la.cmd.Process.Pid)
	}
}

// apiLoginAutoStart 启动浏览器自动登录（重复调用时返回进行中的会话）
func (s *Server) apiLoginAutoStart(w http.ResponseWriter, _ *http.Request) {
	s.loginAutoMu.Lock()
	if la := s.loginAuto; la != nil && la.statusText() == "waiting" {
		s.loginAutoMu.Unlock()
		ok(w, la.snapshot())
		return
	}
	la := &loginAuto{
		status:  "waiting",
		msg:     "正在启动浏览器…",
		cancel:  make(chan struct{}),
		cmdExit: make(chan struct{}),
	}
	s.loginAuto = la
	s.loginAutoMu.Unlock()

	profileDir := filepath.Join(pcsconfig.GetConfigDir(), "gui_login_profile")
	port, cmd, err := launchLoginBrowser("https://pan.baidu.com/", profileDir)
	if err != nil {
		la.setStatus("failed", err.Error())
		ok(w, la.snapshot())
		return
	}
	la.cmd = cmd
	go func() {
		_ = cmd.Wait()
		close(la.cmdExit)
	}()
	go s.runLoginAuto(la, port)
	ok(w, la.snapshot())
}

// apiLoginAutoStatus 查询自动登录会话状态
func (s *Server) apiLoginAutoStatus(w http.ResponseWriter, _ *http.Request) {
	s.loginAutoMu.Lock()
	la := s.loginAuto
	s.loginAutoMu.Unlock()
	if la == nil {
		ok(w, map[string]any{"status": "idle", "msg": ""})
		return
	}
	ok(w, la.snapshot())
}

// apiLoginAutoCancel 取消自动登录并关闭浏览器窗口
func (s *Server) apiLoginAutoCancel(w http.ResponseWriter, _ *http.Request) {
	s.loginAutoMu.Lock()
	la := s.loginAuto
	s.loginAutoMu.Unlock()
	if la == nil {
		ok(w, map[string]any{"status": "idle", "msg": ""})
		return
	}
	la.cancelNow()
	ok(w, la.snapshot())
}

// killLoginAuto 在程序退出时清理自动登录浏览器
func (s *Server) killLoginAuto() {
	s.loginAutoMu.Lock()
	la := s.loginAuto
	s.loginAutoMu.Unlock()
	if la == nil {
		return
	}
	la.cancelNow()
	la.close()
}

func (s *Server) runLoginAuto(la *loginAuto, port int) {
	defer la.close()

	wsURL, err := cdpPageWS(port, 12*time.Second)
	if err != nil {
		la.setStatus("failed", "浏览器调试端口启动失败: "+err.Error())
		return
	}
	ws, err := dialCDP(wsURL, 8*time.Second)
	if err != nil {
		la.setStatus("failed", "连接浏览器失败: "+err.Error())
		return
	}
	la.ws = ws
	if _, err := ws.call("Network.enable", nil); err != nil {
		la.setStatus("failed", "初始化浏览器调试通道失败: "+err.Error())
		return
	}

	deadline := time.Now().Add(10 * time.Minute)
	ticker := time.NewTicker(1500 * time.Millisecond)
	defer ticker.Stop()

	for {
		select {
		case <-la.cancel:
			la.setStatus("canceled", "已取消自动登录")
			return
		case <-la.cmdExit:
			if la.statusText() == "waiting" {
				la.setStatus("failed", "登录窗口已关闭，未检测到登录状态")
			}
			return
		case <-ticker.C:
			if time.Now().After(deadline) {
				la.setStatus("failed", "等待登录超时（10 分钟），请重试")
				return
			}
			cookies, err := ws.Cookies()
			if err != nil {
				continue // 调试通道偶发抖动，下一轮再试
			}
			bduss, stoken, header := extractBaiduCookies(cookies)
			if bduss == "" {
				continue // 还没登录上
			}
			s.opMu.Lock()
			b, err := s.loginWithCookies(header, bduss, "", stoken)
			s.opMu.Unlock()
			if err != nil {
				la.setStatus("failed", err.Error())
				return
			}
			la.setStatus("done", "登录成功："+b.Name)
			return
		}
	}
}
