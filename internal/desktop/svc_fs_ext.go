package desktop

// 只读浏览增强（P4）：递归列目录 + 取下载直链。
//
// 这两个都是对上游已封装接口的薄封装，不新写协议：
//   - 递归列表复用 FilesDirectoriesRecurseList（带 Children 的树，这里扁平展开给前端）；
//   - 直链复用 LocateDownload 定位下载地址；受 appid 授权限制，拿不到时把上游错误透传，
//     不伪造链接。

import (
	"context"
	"encoding/json"
	"errors"
	"path"
	"sort"

	"github.com/qjfoidnh/BaiduPCS-Go/baidupcs"
	"github.com/qjfoidnh/BaiduPCS-Go/baidupcs/pcserror"
)

// recurseParams 递归列目录参数。
type recurseParams struct {
	Path  string `json:"path"`
	By    string `json:"by"`    // name | time | size
	Order string `json:"order"` // asc | desc
}

// recurseEntry 扁平展开后的一条递归条目，Depth 为相对根目录的层级（根为 0）。
type recurseEntry struct {
	lsEntry
	Depth int `json:"depth"`
}

// fsRecurse 递归列出目录下全部文件与子目录，扁平展开并带层级。
// 用途：后续备份 / 统计 / 整目录操作先拿全量清单；大目录调用方需自行控制展示。
func fsRecurse(_ context.Context, raw json.RawMessage) (any, error) {
	p, err := Params[recurseParams](raw)
	if err != nil {
		return nil, err
	}
	pcs, err := requireLogin()
	if err != nil {
		return nil, err
	}
	dir := cleanRemotePath(p.Path)

	by := baidupcs.OrderByName
	switch p.By {
	case "time":
		by = baidupcs.OrderByTime
	case "size":
		by = baidupcs.OrderBySize
	}
	order := baidupcs.OrderAsc
	if p.Order == "desc" {
		order = baidupcs.OrderDesc
	}

	// 回调只用于保持上游递归流程（返回 true 继续下钻），结果统一从返回树里取。
	data := pcs.FilesDirectoriesRecurseList(dir, &baidupcs.OrderOptions{By: by, Order: order},
		func(_ int, _ string, _ *baidupcs.FileDirectory, _ pcserror.Error) bool { return true })

	out := make([]recurseEntry, 0)
	var walk func(list baidupcs.FileDirectoryList, depth int)
	var fN, dN int
	var totalSize int64
	walk = func(list baidupcs.FileDirectoryList, depth int) {
		for _, f := range list {
			if f == nil {
				continue
			}
			e := toEntry(f, dir)
			out = append(out, recurseEntry{lsEntry: e, Depth: depth})
			if f.Isdir {
				dN++
			} else {
				fN++
				totalSize += f.Size
			}
			if f.Children != nil {
				walk(f.Children, depth+1)
			}
		}
	}
	walk(data, 0)

	// 同层按名字排序，保证结果稳定。
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Depth != out[j].Depth {
			return out[i].Depth < out[j].Depth
		}
		return out[i].Name < out[j].Name
	})

	return map[string]any{
		"path":    dir,
		"entries": out,
		"total":   map[string]any{"files": fN, "dirs": dN, "size": totalSize},
	}, nil
}

// directLinkParams 取直链参数。
type directLinkParams struct {
	Path string `json:"path"`
}

// fsDirectLink 取单文件下载直链。拿不到（文件不存在 / 受授权限制）时透传上游错误。
func fsDirectLink(_ context.Context, raw json.RawMessage) (any, error) {
	p, err := Params[directLinkParams](raw)
	if err != nil {
		return nil, err
	}
	pcs, err := requireLogin()
	if err != nil {
		return nil, err
	}
	dir := cleanRemotePath(p.Path)

	info, pcsErr := pcs.LocateDownload(dir)
	if pcsErr != nil {
		return nil, errors.New(pcsErr.Error())
	}
	var link string
	if info != nil && len(info.URLs) > 0 {
		link = info.URLs[0].URL
	}
	if link == "" {
		return nil, errors.New("未获取到下载直链：该文件可能受客户端授权限制，或路径不存在")
	}
	return map[string]any{
		"path": path.Clean(dir),
		"link": link,
	}, nil
}
