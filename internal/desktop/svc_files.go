package desktop

// 网盘整理类写操作：建目录 / 删除 / 重命名 / 移动 / 复制。
//
// 这些操作同步直接调上游协议层，不进后台任务队列（无大文件传输、无进度条），
// 形状与只读方法一致：参数结构体显式声明，出错返回 error，由桥统一回包。
// 搬迁自旧版 pcsgui/api.go 的对应处理，校验口径保持一致。

import (
	"context"
	"encoding/json"
	"errors"
	"path"
	"strings"

	"github.com/qjfoidnh/BaiduPCS-Go/baidupcs"
)

type mkdirParams struct {
	Path string `json:"path"`
}

// fsMkdir 新建远端目录。
func fsMkdir(_ context.Context, raw json.RawMessage) (any, error) {
	p, err := Params[mkdirParams](raw)
	if err != nil {
		return nil, err
	}
	pcs, err := requireLogin()
	if err != nil {
		return nil, err
	}
	dir := cleanRemotePath(p.Path)
	if dir == "/" {
		return nil, errors.New("目录名无效")
	}
	if e := pcs.Mkdir(dir); e != nil {
		return nil, errors.New(e.Error())
	}
	return map[string]any{"path": dir}, nil
}

type removeParams struct {
	Paths []string `json:"paths"`
}

// fsRemove 批量删除远端文件 / 目录（进回收站）。
func fsRemove(_ context.Context, raw json.RawMessage) (any, error) {
	p, err := Params[removeParams](raw)
	if err != nil {
		return nil, err
	}
	pcs, err := requireLogin()
	if err != nil {
		return nil, err
	}
	paths := make([]string, 0, len(p.Paths))
	for _, item := range p.Paths {
		c := cleanRemotePath(item)
		if c == "/" {
			return nil, errors.New("不能删除根目录")
		}
		paths = append(paths, c)
	}
	if len(paths) == 0 {
		return nil, errors.New("请选择要删除的文件或文件夹")
	}
	if e := pcs.Remove(paths...); e != nil {
		return nil, errors.New(e.Error())
	}
	return map[string]any{"removed": len(paths)}, nil
}

type renameParams struct {
	Path    string `json:"path"`
	NewName string `json:"newName"`
}

// fsRename 重命名文件 / 目录（不跨目录）。
func fsRename(_ context.Context, raw json.RawMessage) (any, error) {
	p, err := Params[renameParams](raw)
	if err != nil {
		return nil, err
	}
	src := cleanRemotePath(p.Path)
	name := strings.TrimSpace(p.NewName)
	if src == "/" {
		return nil, errors.New("不能重命名根目录")
	}
	if name == "" || name == "." || name == ".." || strings.ContainsAny(name, `/\`) {
		return nil, errors.New("新名称无效，不能包含 / 或 \\")
	}
	pcs, err := requireLogin()
	if err != nil {
		return nil, err
	}
	dst := path.Join(path.Dir(src), name)
	if dst == src {
		return map[string]any{"path": src}, nil
	}
	if e := pcs.Rename(src, dst); e != nil {
		return nil, errors.New(e.Error())
	}
	return map[string]any{"path": dst}, nil
}

type cpMvParams struct {
	Paths []string `json:"paths"`
	To    string   `json:"to"`
}

// fsCpMv 批量复制 / 移动到目标目录。isCopy=true 为复制，false 为移动。
func fsCpMv(_ context.Context, raw json.RawMessage, isCopy bool) (any, error) {
	p, err := Params[cpMvParams](raw)
	if err != nil {
		return nil, err
	}
	pcs, err := requireLogin()
	if err != nil {
		return nil, err
	}
	dest := cleanRemotePath(p.To)
	if len(p.Paths) == 0 {
		return nil, errors.New("请选择要操作的文件或文件夹")
	}
	items := make([]*baidupcs.CpMvJSON, 0, len(p.Paths))
	for _, item := range p.Paths {
		src := cleanRemotePath(item)
		if src == "/" {
			return nil, errors.New("不能操作根目录")
		}
		if src == dest {
			return nil, errors.New("源目录与目标目录相同")
		}
		// 移动不允许把文件夹放进它自己的子目录，否则会递归套死
		if !isCopy && strings.HasPrefix(dest+"/", src+"/") {
			return nil, errors.New("不能把文件夹移动到它自己的子目录中")
		}
		items = append(items, &baidupcs.CpMvJSON{From: src, To: path.Join(dest, path.Base(src))})
	}
	var e interface{ Error() string }
	if isCopy {
		if pe := pcs.Copy(items...); pe != nil {
			e = pe
		}
	} else {
		if pe := pcs.Move(items...); pe != nil {
			e = pe
		}
	}
	if e != nil {
		return nil, errors.New(e.Error())
	}
	return map[string]any{"count": len(items)}, nil
}

// fsCopy 批量复制到目标目录。
func fsCopy(ctx context.Context, raw json.RawMessage) (any, error) {
	return fsCpMv(ctx, raw, true)
}

// fsMove 批量移动到目标目录。
func fsMove(ctx context.Context, raw json.RawMessage) (any, error) {
	return fsCpMv(ctx, raw, false)
}
