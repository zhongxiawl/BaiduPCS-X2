package pcsgui

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"

	"github.com/qjfoidnh/BaiduPCS-Go/baidupcs"
)

// avatarKeys 按优先级匹配可能的头像字段
var avatarKeys = []string{"avatar_url", "avatar", "portrait", "headimg", "head_img", "head_url", "face"}

// fetchAvatarURL 复用已登录的 Cookie 客户端拉取账号头像地址；拿不到则返回空串
func fetchAvatarURL(pcs *baidupcs.BaiduPCS) string {
	endpoints := []string{
		"https://pan.baidu.com/api/user/getinfo?need_selfinfo=1",
	}
	for _, u := range endpoints {
		req, err := http.NewRequest(http.MethodGet, u, nil)
		if err != nil {
			continue
		}
		resp, err := pcs.GetClient().Do(req)
		if err != nil {
			continue
		}
		body, err := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if err != nil {
			continue
		}
		var data any
		if json.Unmarshal(body, &data) != nil {
			continue
		}
		if a := scanAvatar(data); a != "" {
			return a
		}
	}
	return ""
}

// scanAvatar 递归扫描响应 JSON，返回第一个合法的头像 URL
func scanAvatar(v any) string {
	switch t := v.(type) {
	case map[string]any:
		for _, k := range avatarKeys {
			if s, ok := t[k].(string); ok && isValidAvatarURL(s) {
				return normalizeURL(s)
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

func normalizeURL(s string) string {
	s = strings.TrimSpace(s)
	if strings.HasPrefix(s, "//") {
		return "https:" + s
	}
	return s
}
