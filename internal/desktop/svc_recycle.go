package desktop

// 回收站链路：列出回收站、还原、彻底删除、清空。
//
// 直接同步调上游协议层（与整理类写操作一样，不进后台任务队列），
// 搬迁自旧版 pcsgui/api.go 的 recycle 处理，字段与口径保持一致。

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/qjfoidnh/BaiduPCS-Go/pcsutil/converter"
	"github.com/qjfoidnh/BaiduPCS-Go/pcsutil/pcstime"
)

type recycleListParams struct {
	Page int `json:"page"`
}

// recycleItem 回收站单条记录对外快照。
type recycleItem struct {
	FsID      int64  `json:"fsId"`
	Name      string `json:"name"`
	Path      string `json:"path"`
	IsDir     bool   `json:"isDir"`
	Size      int64  `json:"size"`
	SizeText  string `json:"sizeText"`
	Mtime     int64  `json:"mtime"`
	MtimeText string `json:"mtimeText"`
	Left      int    `json:"left"`
	LeftText  string `json:"leftText"`
}

// recycleList 列出回收站文件 / 目录。
func recycleList(_ context.Context, raw json.RawMessage) (any, error) {
	p, err := Params[recycleListParams](raw)
	if err != nil {
		return nil, err
	}
	page := p.Page
	if page <= 0 {
		page = 1
	}
	pcs, err := requireLogin()
	if err != nil {
		return nil, err
	}
	list, pe := pcs.RecycleList(page)
	if pe != nil {
		return nil, errors.New(pe.Error())
	}
	items := make([]recycleItem, 0, len(list))
	for _, f := range list {
		if f == nil {
			continue
		}
		sizeText := "-"
		if f.Isdir != 1 {
			sizeText = converter.ConvertFileSize(f.Size, 2)
		}
		items = append(items, recycleItem{
			FsID:      f.FsID,
			Name:      f.Filename,
			Path:      f.Path,
			IsDir:     f.Isdir == 1,
			Size:      f.Size,
			SizeText:  sizeText,
			Mtime:     f.Mtime,
			MtimeText: pcstime.FormatTime(f.Mtime),
			Left:      f.LeftTime,
			LeftText:  leftTimeText(f.LeftTime),
		})
	}
	return map[string]any{"page": page, "items": items}, nil
}

// leftTimeText 把剩余秒数格式化为 天 / 小时 / 分钟 文案。
func leftTimeText(left int) string {
	switch {
	case left >= 86400:
		return fmt.Sprintf("%d 天", left/86400)
	case left >= 3600:
		return fmt.Sprintf("%d 小时", left/3600)
	case left > 0:
		return fmt.Sprintf("%d 分钟", left/60)
	}
	return ""
}

type recycleIDsParams struct {
	IDs []int64 `json:"ids"`
}

// recycleRestore 把回收站选中项目还原回原目录。
func recycleRestore(_ context.Context, raw json.RawMessage) (any, error) {
	ids, err := decodeRecycleIDs(raw)
	if err != nil {
		return nil, err
	}
	pcs, err := requireLogin()
	if err != nil {
		return nil, err
	}
	restored, pe := pcs.RecycleRestore(ids...)
	if pe != nil {
		return nil, errors.New(pe.Error())
	}
	return map[string]any{"restored": len(restored)}, nil
}

// recycleDelete 彻底删除回收站选中项目（不可恢复）。
func recycleDelete(_ context.Context, raw json.RawMessage) (any, error) {
	ids, err := decodeRecycleIDs(raw)
	if err != nil {
		return nil, err
	}
	pcs, err := requireLogin()
	if err != nil {
		return nil, err
	}
	if pe := pcs.RecycleDelete(ids...); pe != nil {
		return nil, errors.New(pe.Error())
	}
	return map[string]any{"deleted": len(ids)}, nil
}

type recycleClearParams struct {
	Confirm bool `json:"confirm"`
}

// recycleClear 清空回收站；必须显式 confirm 确认，防止误触。
func recycleClear(_ context.Context, raw json.RawMessage) (any, error) {
	p := recycleClearParams{}
	if len(raw) > 0 && string(raw) != "null" {
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
	}
	if !p.Confirm {
		return nil, errors.New("该操作不可恢复，请确认后再执行")
	}
	pcs, err := requireLogin()
	if err != nil {
		return nil, err
	}
	n, pe := pcs.RecycleClear()
	if pe != nil {
		return nil, errors.New(pe.Error())
	}
	return map[string]any{"cleared": n}, nil
}

// decodeRecycleIDs 解析回收站项目 ID 列表，空列表报错。
func decodeRecycleIDs(raw json.RawMessage) ([]int64, error) {
	p := recycleIDsParams{}
	if len(raw) > 0 && string(raw) != "null" {
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
	}
	if len(p.IDs) == 0 {
		return nil, errors.New("未选择任何项目")
	}
	return p.IDs, nil
}
