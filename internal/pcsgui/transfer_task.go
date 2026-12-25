package pcsgui

// 本文件把「分享转存」做成可在 GUI 进程内执行的任务：
// 任务参数（Args）既能直接展示给用户，也能在失败重试 / 重启恢复后重建执行体。

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// buildTransferArgs 生成转存任务的命令行参数（同时也是持久化与重试的依据）。
//
// 约定格式：
//
//	transfer --link=<分享链接> --pwd=<提取码> --dir=<目标目录>
//	         --fsids=<id1,id2,...> [--names-b64=<base64(JSON 字符串数组)>]
//	         [--collect] [--download]
func buildTransferArgs(spec transferSpec) ([]string, error) {
	if strings.TrimSpace(spec.Link) == "" {
		return nil, errors.New("分享链接不能为空")
	}
	if len(spec.FsIDs) == 0 {
		return nil, errors.New("请至少勾选一个要转存的文件")
	}
	ids := make([]string, 0, len(spec.FsIDs))
	for _, id := range spec.FsIDs {
		ids = append(ids, strconv.FormatInt(id, 10))
	}
	args := []string{
		"transfer",
		"--link=" + spec.Link,
		"--pwd=" + spec.Pwd,
		"--dir=" + spec.Dir,
		"--fsids=" + strings.Join(ids, ","),
	}
	if len(spec.Names) > 0 {
		if raw, err := json.Marshal(spec.Names); err == nil {
			args = append(args, "--names-b64="+base64.StdEncoding.EncodeToString(raw))
		}
	}
	if spec.Collect {
		args = append(args, "--collect")
	}
	if spec.Download {
		args = append(args, "--download")
	}
	return args, nil
}

// parseTransferArgs 从任务参数重建转存规格；格式不符时返回错误，
// 调用方据此退回「普通子进程任务」路径，保证老记录仍可执行。
func parseTransferArgs(args []string) (transferSpec, error) {
	var spec transferSpec
	if len(args) == 0 || args[0] != "transfer" {
		return spec, errors.New("不是转存任务")
	}
	for _, a := range args[1:] {
		switch {
		case strings.HasPrefix(a, "--link="):
			spec.Link = strings.TrimPrefix(a, "--link=")
		case strings.HasPrefix(a, "--pwd="):
			spec.Pwd = strings.TrimPrefix(a, "--pwd=")
		case strings.HasPrefix(a, "--dir="):
			spec.Dir = strings.TrimPrefix(a, "--dir=")
		case strings.HasPrefix(a, "--fsids="):
			for _, part := range strings.Split(strings.TrimPrefix(a, "--fsids="), ",") {
				part = strings.TrimSpace(part)
				if part == "" {
					continue
				}
				id, err := strconv.ParseInt(part, 10, 64)
				if err != nil {
					return spec, fmt.Errorf("fs_id 非法: %s", part)
				}
				spec.FsIDs = append(spec.FsIDs, id)
			}
		case strings.HasPrefix(a, "--names-b64="):
			raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(a, "--names-b64="))
			if err != nil {
				continue
			}
			_ = json.Unmarshal(raw, &spec.Names)
		case a == "--collect":
			spec.Collect = true
		case a == "--download":
			spec.Download = true
		}
	}
	if spec.Link == "" || len(spec.FsIDs) == 0 {
		return spec, errors.New("转存参数不完整")
	}
	return spec, nil
}

// execTransfer 进程内执行一次转存任务：解析分享 → 转存选中项 →（可选）接着下载。
func (s *Server) execTransfer(t *Task, spec transferSpec) error {
	t.logf("解析分享链接…")
	sess, err := s.shareSessionOf(spec.Link, spec.Pwd)
	if err != nil {
		t.logf("解析失败：%v", err)
		return err
	}
	t.logf("分享已解析，准备转存 %d 个选中项到 %s", len(spec.FsIDs), spec.Dir)

	saved, err := s.transferShare(t.ctx, sess, spec, t.logf)
	if err != nil {
		t.logf("转存失败：%v", err)
		return err
	}
	t.logf("转存成功：%s", saved)

	if spec.Download {
		t.logf("开始加入下载队列…")
		paths := s.transferedRemotePaths(spec, sess, saved)
		if len(paths) == 0 {
			t.logf("未能确定转存后的远程路径，跳过自动下载")
			return nil
		}
		for _, p := range paths {
			args := []string{"download", p}
			if _, aerr := s.tasks.Add("download", "下载 "+p, "转存后下载", "", args); aerr != nil {
				t.logf("加入下载失败（%s）：%v", p, aerr)
			} else {
				t.logf("已加入下载：%s", p)
			}
		}
	}
	return nil
}

// transferedRemotePaths 推断转存后的远程路径，供「转存后下载」使用。
// 只下载用户勾选的那几项，而不是整个目标目录（旧实现会整目录打包下载）。
func (s *Server) transferedRemotePaths(spec transferSpec, sess *shareSession, saved string) []string {
	base := cleanRemotePath(spec.Dir)
	if base == "/" || base == "" {
		base = "/我的转存"
	}
	// 整合模式：整批进了同一个子目录，直接用该目录
	if spec.Collect && len(spec.FsIDs) > 1 {
		name := strings.TrimSpace(spec.ToDirName)
		if name == "" {
			name = autoCollectName(spec.Names)
		}
		if name != "" {
			return []string{joinRemotePath(base, name)}
		}
	}
	if len(spec.Names) == len(spec.FsIDs) {
		out := make([]string, 0, len(spec.Names))
		for _, n := range spec.Names {
			if n = strings.TrimSpace(n); n != "" {
				out = append(out, joinRemotePath(base, n))
			}
		}
		if len(out) > 0 {
			return out
		}
	}
	// 兜底：服务端回显的名字列表（逗号分隔，逐个拼）
	var out []string
	for _, n := range strings.Split(saved, ",") {
		if n = strings.TrimSpace(n); n != "" && !strings.Contains(n, "等多个文件") {
			out = append(out, joinRemotePath(base, n))
		}
	}
	return out
}
