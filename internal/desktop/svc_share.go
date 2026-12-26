package desktop

// 我的分享（当前账号已发出的分享链接）：建立分享、列出分享、取消分享。
//
// 不依赖外链解析会话，直接同步调上游 ShareSet / ShareList / ShareCancel / ShareSURLInfo。
// 外链解析、浏览分享目录、勾选转存属另一条会话链路，随后续批次。

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/qjfoidnh/BaiduPCS-Go/baidupcs"
)

// ---------- 建立分享 ----------

type shareCreateParams struct {
	Paths    []string `json:"paths"`
	Pwd      string   `json:"pwd"`
	Period   int      `json:"period"`
	Combined bool     `json:"combined"`
}

// shareCreate 为选中的网盘文件 / 文件夹建立分享链接。
func shareCreate(_ context.Context, raw json.RawMessage) (any, error) {
	p, err := Params[shareCreateParams](raw)
	if err != nil {
		return nil, err
	}
	pcs, err := requireLogin()
	if err != nil {
		return nil, err
	}
	paths := make([]string, 0, len(p.Paths))
	for _, x := range p.Paths {
		if c := cleanRemotePath(x); c != "" {
			paths = append(paths, c)
		}
	}
	if len(paths) == 0 {
		return nil, errors.New("请选择要分享的文件或文件夹")
	}
	pwd := strings.TrimSpace(p.Pwd)
	if pwd != "" && len(pwd) != 4 {
		return nil, errors.New("提取码必须为 4 位字符（留空则自动生成）")
	}
	if p.Period < 0 {
		return nil, errors.New("有效期天数不能为负数")
	}
	shared, pcsErr := pcs.ShareSet(paths, &baidupcs.ShareOption{Password: pwd, Period: p.Period, IsCombined: p.Combined})
	if pcsErr != nil {
		return nil, errors.New(pcsErr.Error())
	}
	if shared == nil {
		return nil, errors.New("分享失败：未返回分享信息")
	}
	fullLink := shared.Link
	text := fmt.Sprintf("链接: %s 提取码: %s", shared.Link, shared.Pwd)
	if shared.Pwd != "" {
		fullLink = shared.Link + "?pwd=" + shared.Pwd
		text = fmt.Sprintf("链接: %s?pwd=%s", shared.Link, shared.Pwd)
	}
	return map[string]any{
		"shareId":  shared.ShareID,
		"link":     shared.Link,
		"pwd":      shared.Pwd,
		"fullLink": fullLink,
		"text":     text,
	}, nil
}

// ---------- 列出我的分享 ----------

type shareListParams struct {
	Page int `json:"page"`
}

// shareListItem 我的分享一条记录对外快照。
type shareListItem struct {
	ShareID int64  `json:"shareId"`
	Link    string `json:"link"`
	Pwd     string `json:"pwd"`
	Path    string `json:"path"`
	Valid   string `json:"valid"`
	Expired bool   `json:"expired"`
	Views   int    `json:"views"`
}

// shareList 列出当前账号已发出的分享记录。
func shareList(_ context.Context, raw json.RawMessage) (any, error) {
	p := shareListParams{Page: 1}
	if len(raw) > 0 && string(raw) != "null" {
		_ = json.Unmarshal(raw, &p)
	}
	if p.Page < 1 {
		p.Page = 1
	}
	pcs, err := requireLogin()
	if err != nil {
		return nil, err
	}
	records, pcsErr := pcs.ShareList(p.Page)
	if pcsErr != nil {
		return nil, errors.New(pcsErr.Error())
	}
	items := make([]shareListItem, 0, len(records))
	for _, rec := range records {
		if rec == nil {
			continue
		}
		valid, expired := "", false
		switch {
		case rec.ExpireType == -1:
			valid, expired = "已过期", true
		case rec.ExpireTime == 0:
			valid = "永久有效"
		default:
			valid = time.Unix(time.Now().Unix()+rec.ExpireTime, 0).Format("2006-01-02 15:04:05") + " 到期"
		}
		pwd := rec.Passwd
		// Passwd 字段上游已废弃，私有分享需再调 ShareSURLInfo 取提取码。
		if rec.Public == 0 && rec.ExpireType != -1 && pwd == "" {
			if info, e := pcs.ShareSURLInfo(rec.ShareID); e == nil && info != nil {
				pwd = strings.TrimSpace(info.Pwd)
			}
		}
		items = append(items, shareListItem{
			ShareID: rec.ShareID,
			Link:    rec.Shortlink,
			Pwd:     pwd,
			Path:    rec.TypicalPath,
			Valid:   valid,
			Expired: expired,
			Views:   rec.ViewCount,
		})
	}
	return map[string]any{"page": p.Page, "items": items}, nil
}

// ---------- 取消分享 ----------

type shareCancelParams struct {
	IDs []int64 `json:"ids"`
}

// shareCancel 取消选中的分享。
func shareCancel(_ context.Context, raw json.RawMessage) (any, error) {
	p := shareCancelParams{}
	if len(raw) > 0 && string(raw) != "null" {
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
	}
	if len(p.IDs) == 0 {
		// 兼容前端传字符串 ID 的情况（避免 JS 大整数精度问题）。
		var alt struct {
			IDs []string `json:"ids"`
		}
		if err := json.Unmarshal(raw, &alt); err == nil && len(alt.IDs) > 0 {
			for _, s := range alt.IDs {
				if n, e := strconv.ParseInt(strings.TrimSpace(s), 10, 64); e == nil {
					p.IDs = append(p.IDs, n)
				}
			}
		}
	}
	if len(p.IDs) == 0 {
		return nil, errors.New("缺少要取消的分享 ID")
	}
	pcs, err := requireLogin()
	if err != nil {
		return nil, err
	}
	if e := pcs.ShareCancel(p.IDs); e != nil {
		return nil, errors.New(e.Error())
	}
	return map[string]any{"canceled": len(p.IDs)}, nil
}
