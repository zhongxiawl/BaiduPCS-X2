package baidupcs

import (
	"fmt"
	"io/ioutil"
	"net/http"

	"github.com/qjfoidnh/BaiduPCS-Go/requester"
	"github.com/tidwall/gjson"
)

// ShareEntry 分享内的一个条目（文件或文件夹）。
// 字段与百度 /share/list 返回对齐，只取本程序用得到的部分，避免把整份 JSON 透给前端。
type ShareEntry struct {
	FsID  int64  `json:"fsid"`  // 分享内唯一 id，转存时用
	Name  string `json:"name"`  // 文件名（server_filename）
	IsDir bool   `json:"isdir"` // 是否文件夹
	Size  int64  `json:"size"`  // 字节数，文件夹为 0
	Path  string `json:"path"`  // 分享内的逻辑路径，如 /电影/xxx.mkv
	MD5   string `json:"md5"`   // 秒传/校验用，可能为空
}

// ListShareDir 列出分享内某一层目录的条目。
//
// listURL 由调用方用 GenerateShareQueryURL("list", params) 构造，params 需含：
// shorturl、root（1=根目录）、dir（root=0 时的子目录）、page、num、bdstoken 等。
// 返回 errno 原始错误码，便于上层区分「提取码错误 / 需要验证 / 操作频繁」并决定是否退避。
//
// 为什么不复用 ExtractShareInfo：后者把整个 list 压成一条 fs_id 字符串，拿不到
// 文件名、大小、是否目录，无法支撑「让用户勾选到底要转存哪几个文件」。
func (pcs *BaiduPCS) ListShareDir(listURL string) (entries []ShareEntry, errno int64, errMsg string) {
	dataReadCloser, panError := pcs.sendReqReturnReadCloser(
		reqTypePan, OperationShareFileSavetoLocal, http.MethodGet, listURL, nil,
		map[string]string{
			"User-Agent":   requester.UserAgent,
			"Content-Type": "application/x-www-form-urlencoded; charset=UTF-8",
		},
	)
	if panError != nil {
		return nil, -1, "请求分享目录失败: " + panError.Error()
	}
	defer dataReadCloser.Close()

	body, readErr := ioutil.ReadAll(dataReadCloser)
	if readErr != nil {
		return nil, -2, "读取分享目录响应失败: " + readErr.Error()
	}
	if !gjson.Valid(string(body)) {
		return nil, -3, "分享目录返回内容不是合法 JSON（可能被风控拦截）"
	}

	if e := gjson.Get(string(body), "errno").Int(); e != 0 {
		return nil, e, fmt.Sprintf("读取分享目录失败，错误码 %d", e)
	}

	gjson.Get(string(body), "list").ForEach(func(_, v gjson.Result) bool {
		entries = append(entries, ShareEntry{
			FsID:  v.Get("fs_id").Int(),
			Name:  v.Get("server_filename").String(),
			IsDir: v.Get("isdir").Int() == 1,
			Size:  v.Get("size").Int(),
			Path:  v.Get("path").String(),
			MD5:   v.Get("md5").String(),
		})
		return true
	})
	return entries, 0, ""
}
