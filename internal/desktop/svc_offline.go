package desktop

// 离线下载（百度网盘云端任务）：列出 / 添加 / 取消 / 删除。
//
// 直接同步调上游协议层，不进后台传输队列；状态文案与口径搬自旧版 pcsgui/api.go。
// 注意：离线任务受服务端任务数与资源可用性限制，失败原因以上游返回为准。

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/qjfoidnh/BaiduPCS-Go/pcsutil/converter"
	"github.com/qjfoidnh/BaiduPCS-Go/pcsutil/pcstime"
)

// offlineStatusText 离线任务状态码 → 文案。
var offlineStatusText = map[int]string{
	0: "下载成功", 1: "进行中", 2: "系统错误", 3: "资源不存在",
	4: "下载超时", 5: "下载失败", 6: "空间不足", 7: "已取消",
}

// offlineItem 离线任务对外快照。
type offlineItem struct {
	TaskID       int64  `json:"taskId"`
	Status       int    `json:"status"`
	StatusText   string `json:"statusText"`
	FileSize     int64  `json:"fileSize"`
	FileSizeText string `json:"fileSizeText"`
	FinishedSize int64  `json:"finishedSize"`
	CreateTime   int64  `json:"createTime"`
	CreateText   string `json:"createText"`
	SavePath     string `json:"savePath"`
	SourceURL    string `json:"sourceUrl"`
	TaskName     string `json:"taskName"`
}

// offlineList 列出云端离线下载任务。
func offlineList(_ context.Context, _ json.RawMessage) (any, error) {
	pcs, err := requireLogin()
	if err != nil {
		return nil, err
	}
	cl, pe := pcs.CloudDlListTask()
	if pe != nil {
		return nil, errors.New(pe.Error())
	}
	items := make([]offlineItem, 0, len(cl))
	for _, t := range cl {
		if t == nil {
			continue
		}
		text := t.StatusText
		if text == "" {
			text = offlineStatusText[t.Status]
		}
		items = append(items, offlineItem{
			TaskID:       t.TaskID,
			Status:       t.Status,
			StatusText:   text,
			FileSize:     t.FileSize,
			FileSizeText: converter.ConvertFileSize(t.FileSize, 2),
			FinishedSize: t.FinishedSize,
			CreateTime:   t.CreateTime,
			CreateText:   pcstime.FormatTime(t.CreateTime),
			SavePath:     t.SavePath,
			SourceURL:    t.SourceURL,
			TaskName:     t.TaskName,
		})
	}
	return map[string]any{"items": items}, nil
}

type offlineAddParams struct {
	URLs []string `json:"urls"`
	Dir  string   `json:"dir"`
}

// offlineAdd 添加离线下载任务；多个地址逐个提交，部分成功也返回。
func offlineAdd(_ context.Context, raw json.RawMessage) (any, error) {
	p, err := Params[offlineAddParams](raw)
	if err != nil {
		return nil, err
	}
	pcs, err := requireLogin()
	if err != nil {
		return nil, err
	}
	dir := cleanRemotePath(p.Dir)
	if dir == "" {
		dir = "/"
	}
	urls := make([]string, 0, len(p.URLs))
	for _, u := range p.URLs {
		if u = strings.TrimSpace(u); u != "" {
			urls = append(urls, u)
		}
	}
	if len(urls) == 0 {
		return nil, errors.New("请填写要离线下载的地址")
	}
	added := make([]int64, 0, len(urls))
	errs := []string{}
	for _, u := range urls {
		id, e := pcs.CloudDlAddTask(u, dir)
		if e != nil {
			errs = append(errs, e.Error())
			continue
		}
		added = append(added, id)
	}
	if len(added) == 0 {
		return nil, errors.New(strings.Join(errs, "; "))
	}
	return map[string]any{"added": added, "errors": errs}, nil
}

type offlineIDsParams struct {
	IDs []int64 `json:"ids"`
}

// offlineCancel 取消选中的离线任务。
func offlineCancel(_ context.Context, raw json.RawMessage) (any, error) {
	ids, err := decodeOfflineIDs(raw)
	if err != nil {
		return nil, err
	}
	pcs, err := requireLogin()
	if err != nil {
		return nil, err
	}
	errs := []string{}
	for _, id := range ids {
		if e := pcs.CloudDlCancelTask(id); e != nil {
			errs = append(errs, e.Error())
		}
	}
	if len(errs) == len(ids) {
		return nil, errors.New(strings.Join(errs, "; "))
	}
	return map[string]any{"canceled": len(ids) - len(errs), "errors": errs}, nil
}

// offlineDelete 从列表删除选中的离线任务记录。
func offlineDelete(_ context.Context, raw json.RawMessage) (any, error) {
	ids, err := decodeOfflineIDs(raw)
	if err != nil {
		return nil, err
	}
	pcs, err := requireLogin()
	if err != nil {
		return nil, err
	}
	errs := []string{}
	for _, id := range ids {
		if e := pcs.CloudDlDeleteTask(id); e != nil {
			errs = append(errs, e.Error())
		}
	}
	if len(errs) == len(ids) {
		return nil, errors.New(strings.Join(errs, "; "))
	}
	return map[string]any{"deleted": len(ids) - len(errs), "errors": errs}, nil
}

// decodeOfflineIDs 解析离线任务 ID 列表，空列表报错。
func decodeOfflineIDs(raw json.RawMessage) ([]int64, error) {
	p := offlineIDsParams{}
	if len(raw) > 0 && string(raw) != "null" {
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
	}
	if len(p.IDs) == 0 {
		return nil, errors.New("缺少离线任务 ID")
	}
	return p.IDs, nil
}

// offlineClear 清空全部离线下载任务记录（上游 ClearTask）。
func offlineClear(_ context.Context, _ json.RawMessage) (any, error) {
	pcs, err := requireLogin()
	if err != nil {
		return nil, err
	}
	total, pe := pcs.CloudDlClearTask()
	if pe != nil {
		return nil, errors.New(pe.Error())
	}
	return map[string]any{"cleared": total}, nil
}
