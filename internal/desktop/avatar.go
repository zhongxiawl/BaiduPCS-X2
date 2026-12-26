package desktop

// 账号头像拉取：复用已登录的 Cookie 客户端请求百度用户信息接口，
// 递归扫描响应 JSON 里可能的头像字段。拿不到就返回空串，前端用占位图标兜底。
//
// 本实现从旧版 pcsgui/avatar.go 平移而来，独立成 desktop 包内部函数，
// 不依赖旧版 HTTP 服务，也不把凭证带出后端。

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"

	"github.com/qjfoidnh/BaiduPCS-Go/baidupcs"
)

// avatarKeys 按优先级匹配可能的头像字段名
var avatarKeys = []string{"avatar_url", "avatar", "portrait", "headimg", "head_img", "head_url", "face"}

// fetchAvatarURL 拉取账号头像地址；失败或无头像时返回空串。
func fetchAvatarURL(pcs *baidupcs.BaiduPCS) string {
	req, err := http.NewRequest(http.MethodGet, "https://pan.baidu.com/api/user/getinfo?need_selfinfo=1", nil)
	if err != nil {
		return ""
	}
	resp, err := pcs.GetClient().Do(req)
	if err != nil {
		return ""
	}
	body, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if err != nil {
		return ""
	}
	var data any
	if json.Unmarshal(body, &data) != nil {
		return ""
	}
	return scanAvatar(data)
}

// scanAvatar 递归扫描响应 JSON，返回第一个合法的头像 URL。
func scanAvatar(v any) string {
	switch t := v.(type) {
	case map[string]any:
		for _, k := range avatarKeys {
			if s, ok := t[k].(string); ok && isValidAvatarURL(s) {
				return normalizeAvatarURL(s)
			}
		}
		for _, sub := range t {
			if a := scanAvatar(sub); a != "" {
				return a
			}
		}
	case []any:
		for _, sub := range t {
			if a := scanAvatar(sub); a != "" {
				return a
			}
		}
	}
	return ""
}

func isValidAvatarURL(s string) bool {
	s = strings.TrimSpace(s)
	return strings.HasPrefix(s, "http://") || strings.HasPrefix(s, "https://") || strings.HasPrefix(s, "//")
}

func normalizeAvatarURL(s string) string {
	s = strings.TrimSpace(s)
	if strings.HasPrefix(s, "//") {
		return "https:" + s
	}
	return s
}
