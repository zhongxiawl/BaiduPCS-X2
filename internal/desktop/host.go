package desktop

// 本文件是新桌面版的业务宿主：把网盘能力注册成桥方法，供前端调用。
//
// 与旧版（pcsgui 里的 http.HandlerFunc 大杂烩）的架构差异：
//   - 每个方法就是一个普通函数 (ctx, params) -> (data, error)，不碰 HTTP、
//     不读写 Header、不关心状态码；返回值直接序列化成 JSON 交给前端。
//   - 参数用结构体显式声明（见各方法的 params 类型），字段名即协议，
//     不再从 URL query 里字符串取参、再各自 strconv。
//   - 出错就返回 error，由桥统一拼成 {ok:false,error}，前端只要判断一个字段。
//
// 本批次（地基）先挂上只读类方法：自检、账号状态、配额、目录列表、日志尾巴。
// 写操作（上传/下载/转存/删除）随后续批次接入，接口形状保持一致。

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/qjfoidnh/BaiduPCS-Go/baidupcs"
	"github.com/qjfoidnh/BaiduPCS-Go/internal/pcsconfig"
	"github.com/qjfoidnh/BaiduPCS-Go/pcsutil/converter"
	"github.com/qjfoidnh/BaiduPCS-Go/pcsutil/pcstime"
)

// globalBridge 是运行期唯一的桥实例。壳层 Run() 在启动时取它，
// 业务侧通过 RegisterBridge 注册方法，两边不需要互相 import 具体实现。
var globalBridge *Bridge

var bridgeOnce sync.Once

// GetBridge 返回全局桥（首次调用时创建）。
// 名字带 Get 前缀是为了避免与 Bridge 类型同名——Go 里类型和函数不能共用一个标识符。
func GetBridge() *Bridge {
	bridgeOnce.Do(func() { globalBridge = NewBridge() })
	return globalBridge
}

// Meta 运行期元信息（版本、路径等），由 main 在启动时填好。
type Meta struct {
	Version   string
	ConfigDir string
	LogPath   string
	WebView2  string // 运行时版本，壳层启动后回填
}

var meta = Meta{}

// SetMeta 由启动入口调用。
func SetMeta(m Meta) { meta = m }

// RegisterAll 注册本批次的方法。
func RegisterAll(b *Bridge) {
	b.Register("app.info", appInfo)
	b.Register("account.state", accountState)
	b.Register("account.quota", accountQuota)
	b.Register("account.profile", accountProfile)
	b.Register("fs.ls", fsList)
	b.Register("fs.meta", fsMeta)
	b.Register("fs.search", fsSearch)
	// 只读浏览增强：递归列目录、取下载直链
	b.Register("fs.recurse", fsRecurse)
	b.Register("fs.direct-link", fsDirectLink)
	// 整理类写操作（同步直调上游）
	b.Register("fs.mkdir", fsMkdir)
	b.Register("fs.remove", fsRemove)
	b.Register("fs.rename", fsRename)
	b.Register("fs.move", fsMove)
	b.Register("fs.copy", fsCopy)
	// 任务中心骨架
	b.Register("task.list", taskList)
	b.Register("task.stats", taskStats)
	b.Register("task.cancel", taskCancel)
	b.Register("task.remove", taskRemove)
	b.Register("task.clear", taskClear)
	// 传输执行器（子进程跑 CLI 子命令）
	b.Register("task.download", taskDownload)
	b.Register("task.upload", taskUpload)
	// 本地文件 / 目录选择对话框（网页拿不到绝对路径，由壳层弹系统对话框）
	b.Register("dialog.pick-files", dialogPickFiles)
	b.Register("dialog.pick-folder", dialogPickFolder)
	b.Register("shell.open-folder", shellOpenFolder)
	// 回收站
	b.Register("recycle.list", recycleList)
	b.Register("recycle.restore", recycleRestore)
	b.Register("recycle.delete", recycleDelete)
	b.Register("recycle.clear", recycleClear)
	// 我的分享
	b.Register("share.create", shareCreate)
	b.Register("share.list", shareList)
	b.Register("share.cancel", shareCancel)
	// 外链解析浏览 + 转存
	b.Register("share.parse", shareParse)
	b.Register("share.transfer", shareTransfer)
	// 离线下载
	b.Register("offline.list", offlineList)
	b.Register("offline.add", offlineAdd)
	b.Register("offline.cancel", offlineCancel)
	b.Register("offline.delete", offlineDelete)
	b.Register("offline.clear", offlineClear)
	b.Register("log.tail", logTail)
	b.Register("selfcheck", selfCheck)
	// 恢复上次运行的任务历史（中断任务仅留档，不复活子进程）。
	taskMgr.LoadHistory()
}

// appInfo 自检用的环境信息：界面、桥、日志位置一目了然，排障时用户截图即可。
func appInfo(_ context.Context, _ json.RawMessage) (any, error) {
	cfg := pcsconfig.GetConfigDir()
	return map[string]any{
		"version":   meta.Version,
		"go":        runtime.Version(),
		"arch":      runtime.GOARCH,
		"os":        runtime.GOOS,
		"configDir": cfg,
		"logPath":   meta.LogPath,
		"webview2":  meta.WebView2,
		"methods":   GetBridge().Methods(),
		"bridge":    GetBridge().Stats(),
	}, nil
}

// accountState 返回登录状态、当前账号、工作目录与保存目录。
// 说明：这里直接读 pcsconfig 的全局 Config，因为桌面版所有写操作都跑在 UI 线程
// 串行执行，不存在旧版 HTTP 并发读写同一份配置的竞态；后续接入任务并发时
// 会改成快照读取（旧版 pcsgui 的 config_snapshot.go 就是这么做的）。
func accountState(_ context.Context, _ json.RawMessage) (any, error) {
	cfg := pcsconfig.Config
	u := cfg.ActiveUser()
	loggedIn := u.UID != 0 && u.BDUSS != ""
	out := map[string]any{
		"loggedIn":  loggedIn,
		"configDir": pcsconfig.GetConfigDir(),
		"saveDir":   cfg.SaveDir,
		"accounts":  len(cfg.BaiduUserList),
	}
	if loggedIn {
		out["user"] = map[string]any{
			"uid":     u.UID,
			"name":    u.Name,
			"workdir": u.Workdir,
			"sex":     u.Sex,
			"age":     u.Age,
		}
		if u.Workdir == "" {
			out["user"].(map[string]any)["workdir"] = "/"
		}
	}
	return out, nil
}

// requireLogin 取当前登录账号对应的客户端；未登录时给出可读提示。
func requireLogin() (*baidupcs.BaiduPCS, error) {
	u := pcsconfig.Config.ActiveUser()
	if u.UID == 0 || u.BDUSS == "" {
		return nil, errors.New("尚未登录百度帐号")
	}
	return pcsconfig.Config.ActiveUserBaiduPCS(), nil
}

// accountQuota 容量信息
func accountQuota(_ context.Context, _ json.RawMessage) (any, error) {
	pcs, err := requireLogin()
	if err != nil {
		return nil, err
	}
	total, used, pcsErr := pcs.QuotaInfo()
	if pcsErr != nil {
		return nil, errors.New(pcsErr.Error())
	}
	left := total - used
	if left < 0 {
		left = 0
	}
	ratio := 0.0
	if total > 0 {
		ratio = float64(used) / float64(total) * 100
	}
	return map[string]any{
		"total": total, "used": used, "left": left, "ratio": ratio,
		"totalText": converter.ConvertFileSize(total, 2),
		"usedText":  converter.ConvertFileSize(used, 2),
		"leftText":  converter.ConvertFileSize(left, 2),
	}, nil
}

// lsEntry 目录条目（前端表格的一行）
type lsEntry struct {
	Name      string `json:"name"`
	Path      string `json:"path"`
	IsDir     bool   `json:"isDir"`
	Size      int64  `json:"size"`
	SizeText  string `json:"sizeText"`
	Mtime     int64  `json:"mtime"`
	MtimeText string `json:"mtimeText"`
	FsID      int64  `json:"fsId"`
	MD5       string `json:"md5"`
}

type lsParams struct {
	Path  string `json:"path"`
	By    string `json:"by"`    // name | time | size
	Order string `json:"order"` // asc | desc
}

// toEntry 把上游 FileDirectory 转成前端表格行；路径优先取上游返回的完整 Path，
// 缺失时按目录 + 文件名拼一个。
func toEntry(f *baidupcs.FileDirectory, dir string) lsEntry {
	p := f.Path
	if p == "" {
		p = path.Join(dir, f.Filename)
	}
	e := lsEntry{
		Name: f.Filename, Path: p, IsDir: f.Isdir,
		Size: f.Size, Mtime: f.Mtime, MtimeText: pcstime.FormatTime(f.Mtime), FsID: f.FsID,
	}
	if f.Isdir {
		e.Size, e.SizeText = 0, "-"
	} else {
		e.SizeText = converter.ConvertFileSize(f.Size, 2)
		e.MD5 = f.MD5
	}
	return e
}

// sortEntries 目录优先、同类按名字字典序，搜索与列表共用同一条目顺序。
func sortEntries(entries []lsEntry) {
	sort.SliceStable(entries, func(i, j int) bool {
		if entries[i].IsDir != entries[j].IsDir {
			return entries[i].IsDir
		}
		return strings.ToLower(entries[i].Name) < strings.ToLower(entries[j].Name)
	})
}

// fsList 列目录。不做分页：桌面版一次拿全量，前端虚拟滚动处理十万级条目，
// 比旧版「每翻一页回源一次 + 5 秒 TTL 缓存」更省事也更快（少一次往返）。
func fsList(_ context.Context, raw json.RawMessage) (any, error) {
	p, err := Params[lsParams](raw)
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
	list, pcsErr := pcs.FilesDirectoriesList(dir, &baidupcs.OrderOptions{By: by, Order: order})
	if pcsErr != nil {
		return nil, errors.New(pcsErr.Error())
	}
	entries := make([]lsEntry, 0, len(list))
	var totalSize int64
	var fN, dN int
	for _, f := range list {
		if f == nil {
			continue
		}
		e := toEntry(f, dir)
		if f.Isdir {
			dN++
		} else {
			fN++
			totalSize += f.Size
		}
		entries = append(entries, e)
	}
	sortEntries(entries)
	return map[string]any{
		"path":    dir,
		"parent":  path.Dir(dir),
		"entries": entries,
		"total": map[string]any{
			"files": fN, "dirs": dN, "size": totalSize,
			"sizeText": converter.ConvertFileSize(totalSize, 2),
		},
	}, nil
}

type metaParams struct {
	Path string `json:"path"`
}

// fsMeta 取单个文件 / 目录元信息（大小、时间、MD5、是否目录）。
func fsMeta(_ context.Context, raw json.RawMessage) (any, error) {
	p, err := Params[metaParams](raw)
	if err != nil {
		return nil, err
	}
	pcs, err := requireLogin()
	if err != nil {
		return nil, err
	}
	dir := cleanRemotePath(p.Path)
	finfo, pcsErr := pcs.FilesDirectoriesMeta(dir)
	if pcsErr != nil {
		return nil, errors.New(pcsErr.Error())
	}
	if finfo == nil {
		return nil, errors.New("未找到该文件")
	}
	return toEntry(finfo, path.Dir(dir)), nil
}

// searchParams 目录 / 全盘搜索参数。
type searchParams struct {
	Path      string `json:"path"`
	Keyword   string `json:"keyword"`
	Recursive bool   `json:"recursive"`
}

// fsSearch 在上游目录（可递归到全盘）按关键字搜索；结果带完整路径。
func fsSearch(_ context.Context, raw json.RawMessage) (any, error) {
	p, err := Params[searchParams](raw)
	if err != nil {
		return nil, err
	}
	kw := strings.TrimSpace(p.Keyword)
	if kw == "" {
		return nil, errors.New("请输入搜索关键字")
	}
	pcs, err := requireLogin()
	if err != nil {
		return nil, err
	}
	dir := cleanRemotePath(p.Path)
	list, pcsErr := pcs.Search(dir, kw, p.Recursive)
	if pcsErr != nil {
		return nil, errors.New(pcsErr.Error())
	}
	entries := make([]lsEntry, 0, len(list))
	var totalSize int64
	var fN, dN int
	for _, f := range list {
		if f == nil {
			continue
		}
		e := toEntry(f, dir)
		if f.Isdir {
			dN++
		} else {
			fN++
			totalSize += f.Size
		}
		entries = append(entries, e)
	}
	sortEntries(entries)
	return map[string]any{
		"keyword":   kw,
		"path":      dir,
		"recursive": p.Recursive,
		"entries":   entries,
		"total": map[string]any{
			"files": fN, "dirs": dN, "size": totalSize,
			"sizeText": converter.ConvertFileSize(totalSize, 2),
		},
	}, nil
}

// accountProfile 当前账号资料 + 头像地址；凭证不下发，只给前端展示用字段。
func accountProfile(_ context.Context, _ json.RawMessage) (any, error) {
	pcs, err := requireLogin()
	if err != nil {
		return nil, err
	}
	u := pcsconfig.Config.ActiveUser()
	workdir := u.Workdir
	if workdir == "" {
		workdir = "/"
	}
	return map[string]any{
		"uid":     u.UID,
		"name":    u.Name,
		"workdir": workdir,
		"sex":     u.Sex,
		"age":     u.Age,
		"avatar":  fetchAvatarURL(pcs),
	}, nil
}

// cleanRemotePath 归一化网盘路径：统一斜杠、补前导 /、清掉 ../ 之类的相对成分。
func cleanRemotePath(p string) string {
	p = strings.TrimSpace(p)
	p = strings.ReplaceAll(p, "\\", "/")
	if p == "" {
		return "/"
	}
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	return path.Clean(p)
}

type tailParams struct {
	Lines int `json:"lines"`
}

// logTail 读日志末尾若干行。前端「诊断」页一键复制，用户回帖就能带上下文。
func logTail(_ context.Context, raw json.RawMessage) (any, error) {
	p, err := Params[tailParams](raw)
	if err != nil || p.Lines <= 0 {
		p.Lines = 200
	}
	if p.Lines > 2000 {
		p.Lines = 2000
	}
	if meta.LogPath == "" {
		return map[string]any{"path": "", "lines": []string{}}, nil
	}
	data, rerr := os.ReadFile(meta.LogPath)
	if rerr != nil {
		if os.IsNotExist(rerr) {
			return map[string]any{"path": meta.LogPath, "lines": []string{}}, nil
		}
		return nil, rerr
	}
	all := strings.Split(strings.TrimRight(string(data), "\n"), "\n")
	if len(all) > p.Lines {
		all = all[len(all)-p.Lines:]
	}
	return map[string]any{"path": meta.LogPath, "lines": all}, nil
}

type checkItem struct {
	Name string `json:"name"`
	OK   bool   `json:"ok"`
	Info string `json:"info"`
}

// selfCheck 逐项检查运行前提，任何一项失败都能直接看出原因，
// 而不是让用户面对「窗口一闪就没了」。
func selfCheck(_ context.Context, _ json.RawMessage) (any, error) {
	items := []checkItem{}

	// 1) 配置目录可写
	cfgDir := pcsconfig.GetConfigDir()
	writable := true
	probe := filepath.Join(cfgDir, ".x2_probe")
	if err := os.MkdirAll(cfgDir, 0o755); err != nil {
		writable = false
	} else if err := os.WriteFile(probe, []byte("1"), 0o644); err != nil {
		writable = false
	} else {
		os.Remove(probe)
	}
	items = append(items, checkItem{"配置目录可写", writable, cfgDir})

	// 2) 登录态
	_, lerErr := requireLogin()
	items = append(items, checkItem{"已登录百度帐号", lerErr == nil, errText(lerErr)})

	// 3) WebView2 运行时
	items = append(items, checkItem{"WebView2 运行时", meta.WebView2 != "", meta.WebView2})

	// 4) 桥方法数
	n := len(GetBridge().Methods())
	items = append(items, checkItem{"桥方法已注册", n > 0, fmt.Sprintf("%d 个方法", n)})

	return map[string]any{"items": items, "time": time.Now().Format("2006-01-02 15:04:05")}, nil
}

func errText(err error) string {
	if err == nil {
		return "正常"
	}
	return err.Error()
}
