package desktop

// 本地文件 / 目录选择对话框的桥方法。
// 网页拿不到本地绝对路径，由壳层弹系统对话框，回传绝对路径给前端，再由上传任务使用。

import (
	"context"
	"encoding/json"
)

type pickFilesParams struct {
	Multiple bool `json:"multiple"`
}

// dialogPickFiles 弹出系统文件选择对话框；返回所选本地绝对路径，取消时为空列表。
func dialogPickFiles(_ context.Context, raw json.RawMessage) (any, error) {
	p := pickFilesParams{Multiple: true} // 缺省多选
	if len(raw) > 0 && string(raw) != "null" {
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
	}
	paths, err := pickLocalFiles("选择要上传的文件", p.Multiple)
	if err != nil {
		return nil, err
	}
	return map[string]any{"paths": paths}, nil
}

// dialogPickFolder 弹出系统目录选择对话框；返回所选本地绝对路径，取消时为空串。
func dialogPickFolder(_ context.Context, _ json.RawMessage) (any, error) {
	path, err := pickLocalFolder("选择要上传的目录")
	if err != nil {
		return nil, err
	}
	return map[string]any{"path": path}, nil
}
