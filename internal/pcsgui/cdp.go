package pcsgui

import (
	"bufio"
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// 本文件实现一个最小可用的 Chrome DevTools Protocol（CDP）客户端，
// 仅用于读取浏览器内的 Cookie（Network.getAllCookies）。
// 不引入第三方 WebSocket 库，全部基于 Go 标准库。

// cdpCookie 是 CDP 返回的一条 Cookie（只保留我们需要的字段）
type cdpCookie struct {
	Name    string  `json:"name"`
	Value   string  `json:"value"`
	Domain  string  `json:"domain"`
	Path    string  `json:"path"`
	Secure  bool    `json:"secure"`
	Expires float64 `json:"expires"`
}

type cdpClient struct {
	conn    net.Conn
	reader  *bufio.Reader
	writeMu sync.Mutex

	idMu    sync.Mutex
	nextID  int
	pendMu  sync.Mutex
	pending map[int]chan map[string]any
}

// dialCDP 连接到 CDP 页面目标的 WebSocket 调试地址（ws://127.0.0.1:port/...）
func dialCDP(wsURL string, timeout time.Duration) (*cdpClient, error) {
	u, err := url.Parse(wsURL)
	if err != nil {
		return nil, err
	}
	host := u.Host
	if !strings.Contains(host, ":") {
		host += ":80"
	}
	conn, err := net.DialTimeout("tcp", host, timeout)
	if err != nil {
		return nil, err
	}
	if err := conn.SetDeadline(time.Now().Add(timeout)); err != nil {
		_ = conn.Close()
		return nil, err
	}

	key := make([]byte, 16)
	_, _ = rand.Read(key)

	path := u.RequestURI()
	req := "GET " + path + " HTTP/1.1\r\n" +
		"Host: " + host + "\r\n" +
		"Upgrade: websocket\r\n" +
		"Connection: Upgrade\r\n" +
		"Sec-WebSocket-Key: " + base64.StdEncoding.EncodeToString(key) + "\r\n" +
		"Sec-WebSocket-Version: 13\r\n\r\n"

	if _, err := conn.Write([]byte(req)); err != nil {
		_ = conn.Close()
		return nil, err
	}
	br := bufio.NewReader(conn)
	// 读取握手响应头（到 \r\n\r\n）
	resp, err := http.ReadResponse(br, nil)
	if err != nil {
		_ = conn.Close()
		return nil, err
	}
	if resp.StatusCode != http.StatusSwitchingProtocols {
		_ = conn.Close()
		return nil, fmt.Errorf("CDP 握手失败，HTTP %d", resp.StatusCode)
	}
	_ = conn.SetDeadline(time.Time{})

	c := &cdpClient{
		conn:    conn,
		reader:  br,
		pending: make(map[int]chan map[string]any),
	}
	go c.readLoop()
	return c, nil
}

// Close 关闭调试连接
func (c *cdpClient) Close() error {
	_ = c.writeFrame(0x8, nil) // close 帧
	return c.conn.Close()
}

// call 发送一条 CDP 命令并等待对应响应
func (c *cdpClient) call(method string, params map[string]any) (map[string]any, error) {
	c.idMu.Lock()
	c.nextID++
	id := c.nextID
	c.idMu.Unlock()

	ch := make(chan map[string]any, 1)
	c.pendMu.Lock()
	c.pending[id] = ch
	c.pendMu.Unlock()
	defer func() {
		c.pendMu.Lock()
		delete(c.pending, id)
		c.pendMu.Unlock()
	}()

	msg := map[string]any{"id": id, "method": method}
	if len(params) > 0 {
		msg["params"] = params
	}
	if err := c.writeJSON(msg); err != nil {
		return nil, err
	}

	select {
	case resp := <-ch:
		if errMsg, ok := resp["error"].(map[string]any); ok {
			if m, ok := errMsg["message"].(string); ok {
				return nil, errors.New(m)
			}
			return nil, errors.New("CDP 命令返回错误")
		}
		result, _ := resp["result"].(map[string]any)
		return result, nil
	case <-time.After(8 * time.Second):
		return nil, errors.New("CDP 响应超时")
	}
}

// Cookies 读取浏览器内全部 Cookie
func (c *cdpClient) Cookies() ([]cdpCookie, error) {
	result, err := c.call("Network.getAllCookies", nil)
	if err != nil {
		return nil, err
	}
	raw, _ := result["cookies"].([]any)
	out := make([]cdpCookie, 0, len(raw))
	for _, item := range raw {
		b, err := json.Marshal(item)
		if err != nil {
			continue
		}
		var ck cdpCookie
		if json.Unmarshal(b, &ck) == nil {
			out = append(out, ck)
		}
	}
	return out, nil
}

func (c *cdpClient) writeJSON(v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return c.writeFrame(0x1, b)
}

// writeFrame 写一个 WebSocket 帧（客户端帧必须掩码）
func (c *cdpClient) writeFrame(opcode byte, payload []byte) error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()

	mask := make([]byte, 4)
	_, _ = rand.Read(mask)

	var hdr bytes.Buffer
	b0 := byte(0x80) | opcode
	hdr.WriteByte(b0)

	n := len(payload)
	maskFlag := byte(0x80)
	switch {
	case n < 126:
		hdr.WriteByte(maskFlag | byte(n))
	case n < 65536:
		hdr.WriteByte(maskFlag | 126)
		hdr.WriteByte(byte(n >> 8))
		hdr.WriteByte(byte(n))
	default:
		hdr.WriteByte(maskFlag | 127)
		var b [8]byte
		for i := 7; i >= 0; i-- {
			b[i] = byte(n >> (8 * (7 - i)))
		}
		hdr.Write(b[:])
	}
	hdr.Write(mask)

	masked := make([]byte, n)
	for i := 0; i < n; i++ {
		masked[i] = payload[i] ^ mask[i%4]
	}
	if _, err := c.conn.Write(append(hdr.Bytes(), masked...)); err != nil {
		return err
	}
	return nil
}

// readLoop 持续读取 WebSocket 帧并分发到等待中的调用
func (c *cdpClient) readLoop() {
	for {
		opcode, payload, err := readFrame(c.reader)
		if err != nil {
			c.failPending(err)
			return
		}
		switch opcode {
		case 0x9: // ping → 回 pong
			_ = c.writeFrame(0xA, payload)
		case 0x8: // close
			c.failPending(errors.New("调试连接已关闭"))
			return
		case 0x1, 0x0:
			var msg map[string]any
			if json.Unmarshal(payload, &msg) != nil {
				continue
			}
			idFloat, hasID := msg["id"].(float64)
			if !hasID {
				continue // 通知事件，自动登录流程不使用
			}
			id := int(idFloat)
			c.pendMu.Lock()
			ch := c.pending[id]
			c.pendMu.Unlock()
			if ch != nil {
				select {
				case ch <- msg:
				default:
				}
			}
		}
	}
}

func (c *cdpClient) failPending(err error) {
	c.pendMu.Lock()
	for _, ch := range c.pending {
		select {
		case ch <- map[string]any{"error": map[string]any{"message": err.Error()}}:
		default:
		}
	}
	c.pendMu.Unlock()
}

// readFrame 读取一个完整帧（含 continuation 分片重组）。
// 返回的 opcode 是**首帧**的 opcode：分片消息的后续帧 opcode 为 0，
// 若返回最后一帧的 opcode，分片文本消息会被误判成 0x0（原来就是这个问题，
// 靠调用方把 0x0 与 0x1 同等看待才没出事）。
func readFrame(r *bufio.Reader) (opcode byte, payload []byte, err error) {
	var buf bytes.Buffer
	first := -1 // 首帧 opcode，未读到首帧时为 -1
	for {
		var h [2]byte
		if _, err = io.ReadFull(r, h[:]); err != nil {
			return 0, nil, err
		}
		fin := h[0]&0x80 != 0
		op := h[0] & 0x0f
		if first < 0 {
			first = int(op)
		}
		masked := h[1]&0x80 != 0
		length := int(h[1] & 0x7f)
		switch length {
		case 126:
			var ext [2]byte
			if _, err = io.ReadFull(r, ext[:]); err != nil {
				return 0, nil, err
			}
			length = int(ext[0])<<8 | int(ext[1])
		case 127:
			var ext [8]byte
			if _, err = io.ReadFull(r, ext[:]); err != nil {
				return 0, nil, err
			}
			length = 0
			for i := 0; i < 8; i++ {
				length = length<<8 | int(ext[i])
			}
		}
		var mask [4]byte
		if masked {
			if _, err = io.ReadFull(r, mask[:]); err != nil {
				return 0, nil, err
			}
		}
		p := make([]byte, length)
		if _, err = io.ReadFull(r, p); err != nil {
			return 0, nil, err
		}
		if masked {
			for i := 0; i < length; i++ {
				p[i] ^= mask[i%4]
			}
		}
		buf.Write(p)
		if fin {
			return byte(first), buf.Bytes(), nil
		}
		// 分片：继续读下一个 continuation 帧（opcode 已记录在 first，不再覆盖）
	}
}

// freePort 申请一个本机空闲端口（拿给浏览器远程调试使用）
func freePort() (int, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port, nil
}

// cdpTarget 是 /json/list 里的一个页面/目标
type cdpTarget struct {
	Type                 string `json:"type"`
	URL                  string `json:"url"`
	WebSocketDebuggerURL string `json:"webSocketDebuggerUrl"`
}

// cdpPageWS 轮询调试端口，返回第一个页面目标的 WebSocket 地址
func cdpPageWS(port int, timeout time.Duration) (string, error) {
	client := &http.Client{Timeout: 2 * time.Second}
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		resp, err := client.Get(fmt.Sprintf("http://127.0.0.1:%d/json/list", port))
		if err == nil && resp.StatusCode == http.StatusOK {
			var targets []cdpTarget
			if json.NewDecoder(resp.Body).Decode(&targets) == nil {
				_ = resp.Body.Close()
				for _, t := range targets {
					if t.Type == "page" && t.WebSocketDebuggerURL != "" {
						return t.WebSocketDebuggerURL, nil
					}
				}
			} else {
				_ = resp.Body.Close()
			}
		} else if resp != nil {
			_ = resp.Body.Close()
		}
		time.Sleep(500 * time.Millisecond)
	}
	return "", errors.New("等待浏览器调试端口超时")
}

// extractBaiduCookies 从 Cookie 列表中挑出百度域名相关项，
// 返回 BDUSS、STOKEN 与拼成 Cookie 请求头的整段字符串。
func extractBaiduCookies(cookies []cdpCookie) (bduss, stoken, cookieHeader string) {
	var parts []string
	for _, ck := range cookies {
		if !isBaiduDomain(ck.Domain) {
			continue
		}
		name := strings.TrimSpace(ck.Name)
		if name == "" {
			continue
		}
		parts = append(parts, name+"="+ck.Value)
		switch name {
		case "BDUSS":
			bduss = ck.Value
		case "STOKEN":
			stoken = ck.Value
		}
	}
	return bduss, stoken, strings.Join(parts, "; ")
}

func isBaiduDomain(domain string) bool {
	domain = strings.TrimPrefix(domain, ".")
	if domain == "baidu.com" {
		return true
	}
	return strings.HasSuffix(domain, ".baidu.com")
}
