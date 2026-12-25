package pcsgui

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/qjfoidnh/BaiduPCS-Go/baidupcs"
	"github.com/qjfoidnh/BaiduPCS-Go/internal/pcsconfig"
	"github.com/qjfoidnh/BaiduPCS-Go/pcsutil/converter"
	"github.com/qjfoidnh/BaiduPCS-Go/pcsutil/pcstime"
)

// ---------- 响应辅助 ----------

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_, _ = fmt.Fprintf(w, "%s", mustJSON(v))
}

func errResp(msg string) map[string]any { return map[string]any{"ok": false, "error": msg} }

func mustJSON(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return `{"ok":false,"error":"JSON 编码失败"}`
	}
	return string(b)
}

func parseInt(s string) (int, error) { return strconv.Atoi(strings.TrimSpace(s)) }

func ok(w http.ResponseWriter, data any) {
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "data": data})
}

func fail(w http.ResponseWriter, err error) {
	if err == nil {
		err = errors.New("未知错误")
	}
	writeJSON(w, http.StatusOK, errResp(err.Error()))
}

// cleanRemotePath 规范化网盘路径：统一斜杠、去除多余层级，始终以 "/" 开头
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

func requireLogin() (*baidupcs.BaiduPCS, error) {
	u := pcsconfig.Config.ActiveUser()
	if u.UID == 0 || u.BDUSS == "" {
		return nil, errors.New("请先登录百度帐号")
	}
	return pcsconfig.Config.ActiveUserBaiduPCS(), nil
}

// mutatePaths 会改动网盘目录结构的接口路径：调用后整体失效目录列表缓存（P1-2）。
var mutatePaths = map[string]struct{}{
	"/api/mkdir": {}, "/api/remove": {}, "/api/rename": {}, "/api/move": {}, "/api/copy": {},
	"/api/recycle/restore": {}, "/api/recycle/delete": {}, "/api/recycle/clear": {},
	"/api/offline/add": {}, "/api/offline/cancel": {}, "/api/offline/delete": {},
	"/api/sharecancel": {},
}

// handleAPI 是 /api/* 的统一入口
func (s *Server) handleAPI(w http.ResponseWriter, r *http.Request) {
	s.touch()
	defer func() {
		rec := recover()
		if rec != nil {
			fail(w, fmt.Errorf("内部错误: %v", rec))
		}
		// 写操作后清目录缓存；失败也清，避免脏数据残留到 TTL 结束。
		if _, ok := mutatePaths[r.URL.Path]; ok {
			s.lsCache.invalidate()
		}
	}()

	switch r.URL.Path {
	case "/api/ping":
		ok(w, map[string]any{"version": s.version, "pid": os.Getpid()})
	case "/api/heartbeat":
		ok(w, nil)
	case "/api/events":
		s.apiEvents(w, r)
	case "/api/state":
		s.apiState(w, r)
	case "/api/clipboard":
		ok(w, map[string]any{"text": readClipboardText()})
	case "/api/quota":
		s.apiQuota(w, r)
	case "/api/ls":
		s.apiLs(w, r)
	case "/api/search":
		s.apiSearch(w, r)
	case "/api/login":
		s.apiLogin(w, r)
	case "/api/login-auto":
		if r.Method == http.MethodPost {
			s.apiLoginAutoStart(w, r)
		} else {
			s.apiLoginAutoStatus(w, r)
		}
	case "/api/login-auto/status":
		s.apiLoginAutoStatus(w, r)
	case "/api/login-auto/cancel":
		s.apiLoginAutoCancel(w, r)
	case "/api/logout":
		s.apiLogout(w, r)
	case "/api/su":
		s.apiSu(w, r)
	case "/api/mkdir":
		s.apiMkdir(w, r)
	case "/api/remove":
		s.apiRemove(w, r)
	case "/api/rename":
		s.apiRename(w, r)
	case "/api/move":
		s.apiCpMv(w, r, false)
	case "/api/copy":
		s.apiCpMv(w, r, true)
	case "/api/share":
		s.apiShare(w, r)
	case "/api/sharelist":
		s.apiShareList(w, r)
	case "/api/sharecancel":
		s.apiShareCancel(w, r)
	case "/api/offline/list":
		s.apiOfflineList(w, r)
	case "/api/offline/add":
		s.apiOfflineAdd(w, r)
	case "/api/offline/cancel":
		s.apiOfflineCancel(w, r)
	case "/api/offline/delete":
		s.apiOfflineDelete(w, r)
	case "/api/recycle/list":
		s.apiRecycleList(w, r)
	case "/api/recycle/restore":
		s.apiRecycleRestore(w, r)
	case "/api/recycle/delete":
		s.apiRecycleDelete(w, r)
	case "/api/recycle/clear":
		s.apiRecycleClear(w, r)
	case "/api/config":
		if r.Method == http.MethodPost {
			s.apiConfigSet(w, r)
		} else {
			s.apiConfigGet(w, r)
		}
	case "/api/avatar":
		s.apiAvatar(w, r)
	case "/api/pick":
		s.apiPick(w, r)
	case "/api/openpath":
		s.apiOpenPath(w, r)
	case "/api/openlogdir":
		s.apiOpenLogDir(w, r)
	case "/api/quit":
		ok(w, map[string]any{"bye": true})
		go func() {
			time.Sleep(300 * time.Millisecond)
			s.shutdown()
		}()
	// 任务相关
	case "/api/download":
		s.apiDownload(w, r)
	case "/api/upload":
		s.apiUpload(w, r)
	case "/api/transfer":
		s.apiTransfer(w, r)
	case "/api/share/parse":
		s.apiShareParse(w, r)
	case "/api/share/browse":
		s.apiShareBrowse(w, r)
	case "/api/tasks":
		s.apiTasks(w, r)
	case "/api/task/cancel":
		s.apiTaskCancel(w, r)
	case "/api/task/retry":
		s.apiTaskRetry(w, r)
	case "/api/task/clear":
		s.apiTaskClear(w, r)
	case "/api/task/cancel-all":
		s.tasks.CancelAll()
		ok(w, s.tasks.Stats())
	case "/api/task/retry-all":
		s.tasks.RetryAllFailed()
		ok(w, s.tasks.Stats())
	case "/api/stats":
		s.apiStats(w, r)
	case "/api/config/export":
		s.apiConfigExport(w, r)
	case "/api/config/import":
		s.apiConfigImport(w, r)
	case "/api/cleanup/list":
		s.apiCleanupList(w, r)
	case "/api/cleanup/remove":
		s.apiCleanupRemove(w, r)
	case "/api/upload/stage":
		s.apiUploadStage(w, r)
	default:
		writeJSON(w, http.StatusNotFound, errResp("接口不存在"))
	}
}

// apiEvents 是一条 SSE 长连接：界面打开期间一直保持，窗口关闭时连接断开，
// 看门狗据此判断程序应该退出；同时订阅后端事件总线（P1-1），把任务 / 状态 /
// 配额等变更实时推给前端；每 10 秒再发一个注释行保活兜底。
func (s *Server) apiEvents(w http.ResponseWriter, r *http.Request) {
	flusher, okFlush := w.(http.Flusher)
	if !okFlush {
		fail(w, errors.New("当前服务不支持流式响应"))
		return
	}
	h := w.Header()
	h.Set("Content-Type", "text/event-stream; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("Connection", "keep-alive")
	h.Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	_, _ = fmt.Fprint(w, "retry: 1000\n\n: connected\n\n")
	flusher.Flush()

	ch := s.bus.subscribe()
	defer s.bus.unsubscribe(ch)

	s.conns.Add(1)
	defer s.conns.Add(-1)
	s.touch()

	tk := time.NewTicker(10 * time.Second)
	defer tk.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-s.stopCh:
			return
		case ev := <-ch:
			if _, err := fmt.Fprint(w, string(ev.encode())); err != nil {
				return
			}
			flusher.Flush()
			s.touch()
		case <-tk.C:
			if _, err := fmt.Fprint(w, ": ping\n\n"); err != nil {
				return
			}
			flusher.Flush()
			s.touch()
		}
	}
}

type accountInfo struct {
	UID     uint64 `json:"uid"`
	Name    string `json:"name"`
	Active  bool   `json:"active"`
	Workdir string `json:"workdir"`
	SaveDir string `json:"saveDir"`
}

func (s *Server) apiState(w http.ResponseWriter, _ *http.Request) {
	snap := s.snapshot()
	loggedIn := snap.ActiveUID != 0
	state := map[string]any{
		"version":    s.version,
		"configDir":  pcsconfig.GetConfigDir(),
		"logFile":    logPath(),
		"loggedIn":   loggedIn,
		"saveRoot":   snap.SaveDir,
		"defaultDir": "/",
		"systemDark": SystemDarkMode(),
	}
	if loggedIn {
		state["user"] = map[string]any{
			"uid": snap.ActiveUID, "name": snap.ActiveName, "sex": snap.ActiveSex, "age": snap.ActiveAge, "workdir": snap.ActiveWorkdir,
		}
		state["saveRoot"] = snap.ActiveSavePath
		// 登录后固定进入网盘根目录，不沿用转存时写入的 Workdir（避免落地到 /我的转存）
		state["defaultDir"] = "/"
	}
	accounts := make([]accountInfo, 0, len(snap.Accounts))
	for _, a := range snap.Accounts {
		accounts = append(accounts, accountInfo(a))
	}
	state["accounts"] = accounts
	ok(w, state)
}

func (s *Server) apiQuota(w http.ResponseWriter, _ *http.Request) {
	pcs, err := requireLogin()
	if err != nil {
		fail(w, err)
		return
	}
	quota, used, pcsErr := pcs.QuotaInfo()
	if pcsErr != nil {
		fail(w, errors.New(pcsErr.Error()))
		return
	}
	ratio := 0.0
	if quota > 0 {
		ratio = float64(used) / float64(quota) * 100
	}
	free := quota - used
	if free < 0 {
		free = 0
	}
	ok(w, map[string]any{
		"name":      s.snapshot().ActiveName,
		"total":     quota,
		"used":      used,
		"left":      free,
		"ratio":     ratio,
		"totalText": converter.ConvertFileSize(quota, 2),
		"usedText":  converter.ConvertFileSize(used, 2),
		"leftText":  converter.ConvertFileSize(free, 2),
	})
}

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

func toLsEntries(dir string, list baidupcs.FileDirectoryList) ([]lsEntry, int, int, int64) {
	entries := make([]lsEntry, 0, len(list))
	var totalSize int64
	var fN, dN int
	for _, f := range list {
		if f == nil {
			continue
		}
		e := lsEntry{
			Name: f.Filename, Path: path.Join(dir, f.Filename), IsDir: f.Isdir,
			Size: f.Size, Mtime: f.Mtime, MtimeText: pcstime.FormatTime(f.Mtime), FsID: f.FsID,
		}
		if f.Isdir {
			e.Size = 0
			e.SizeText = "-"
			dN++
		} else {
			e.SizeText = converter.ConvertFileSize(f.Size, 2)
			e.MD5 = f.MD5
			fN++
			totalSize += f.Size
		}
		entries = append(entries, e)
	}
	return entries, fN, dN, totalSize
}

// queryInt 从查询串读取整数；非法 / 缺省时回退 defaultVal。
func queryInt(q url.Values, key string, defaultVal int) int {
	if s := strings.TrimSpace(q.Get(key)); s != "" {
		if n, err := strconv.Atoi(s); err == nil {
			return n
		}
	}
	return defaultVal
}

// paginateEntries 对完整条目切片做分页切片。
// page 从 1 开始；size 为每页条数；越界页码收敛到首/末页，空列表总页数记 1。
// 返回当前页切片与总页数（纯函数，便于单测）。
func paginateEntries(full []lsEntry, page, size int) (pageItems []lsEntry, totalPages int) {
	total := len(full)
	if size < 1 {
		size = 100
	}
	totalPages = 1
	if total > 0 {
		totalPages = (total + size - 1) / size
	}
	if page < 1 {
		page = 1
	}
	if page > totalPages {
		page = totalPages
	}
	start := (page - 1) * size
	end := start + size
	if start > total {
		start = total
	}
	if end > total {
		end = total
	}
	return full[start:end], totalPages
}

func (s *Server) apiLs(w http.ResponseWriter, r *http.Request) {
	pcs, err := requireLogin()
	if err != nil {
		fail(w, err)
		return
	}
	q := r.URL.Query()
	dir := cleanRemotePath(q.Get("path"))
	by := baidupcs.OrderByName
	switch q.Get("by") {
	case "time":
		by = baidupcs.OrderByTime
	case "size":
		by = baidupcs.OrderBySize
	}
	order := baidupcs.OrderAsc
	if q.Get("order") == "desc" {
		order = baidupcs.OrderDesc
	}
	// 分页参数：page 从 1 开始，size 默认 100、上限 500。
	page := queryInt(q, "page", 1)
	size := queryInt(q, "size", 100)
	if size < 1 {
		size = 100
	}
	if size > 500 {
		size = 500
	}
	// 短 TTL 缓存（P1-2）：同一目录 + 排序方式在 5 秒内重复请求直接返回缓存。
	// 缓存保存完整条目，分页切片在命中后再做，避免翻页击穿缓存回源。
	cacheKey := dir + "|" + q.Get("by") + "|" + q.Get("order")
	var fullPayload map[string]any
	if cached, hit := s.lsCache.get(cacheKey); hit {
		fullPayload = cached
	} else {
		fdl, pcsErr := pcs.FilesDirectoriesList(dir, &baidupcs.OrderOptions{By: by, Order: order})
		if pcsErr != nil {
			fail(w, errors.New(pcsErr.Error()))
			return
		}
		entries, fN, dN, totalSize := toLsEntries(dir, fdl)
		fullPayload = map[string]any{
			"path":    dir,
			"parent":  path.Dir(dir),
			"entries": entries,
			"total": map[string]any{
				"files": fN, "dirs": dN, "size": totalSize,
				"sizeText": converter.ConvertFileSize(totalSize, 2),
			},
		}
		s.lsCache.set(cacheKey, fullPayload)
	}

	// 从完整条目里切出当前页；entries 以 []lsEntry 形式缓存。
	fullEntries, _ := fullPayload["entries"].([]lsEntry)
	pageItems, totalPages := paginateEntries(fullEntries, page, size)
	resp := map[string]any{
		"path":       fullPayload["path"],
		"parent":     fullPayload["parent"],
		"entries":    pageItems,
		"total":      fullPayload["total"],
		"page":       page,
		"size":       size,
		"totalItems": len(fullEntries),
		"totalPages": totalPages,
	}
	ok(w, resp)
}

func (s *Server) apiSearch(w http.ResponseWriter, r *http.Request) {
	pcs, err := requireLogin()
	if err != nil {
		fail(w, err)
		return
	}
	q := r.URL.Query()
	kw := strings.TrimSpace(q.Get("q"))
	if kw == "" {
		fail(w, errors.New("请输入搜索关键字"))
		return
	}
	dir := cleanRemotePath(q.Get("path"))
	recursive := q.Get("r") == "1"
	fdl, pcsErr := pcs.Search(dir, kw, recursive)
	if pcsErr != nil {
		fail(w, errors.New(pcsErr.Error()))
		return
	}
	entries, fN, dN, totalSize := toLsEntries("", fdl)
	// 搜索结果展示完整路径
	for i, f := range fdl {
		if f != nil && i < len(entries) {
			entries[i].Path = f.Path
			entries[i].IsDir = f.Isdir
		}
	}
	ok(w, map[string]any{
		"keyword": kw, "path": dir, "recursive": recursive, "entries": entries,
		"total": map[string]any{"files": fN, "dirs": dN, "size": totalSize, "sizeText": converter.ConvertFileSize(totalSize, 2)},
	})
}

// loginWithCookies 用 Cookie 串或 BDUSS/STOKEN 登录并落配置（手动登录与浏览器自动登录共用）
func (s *Server) loginWithCookies(cookies, bduss, ptoken, stoken string) (*pcsconfig.Baidu, error) {
	cfg := pcsconfig.Config
	var (
		b   *pcsconfig.Baidu
		err error
	)
	switch {
	case cookies != "":
		if !strings.Contains(cookies, "BDUSS=") {
			return nil, errors.New("cookie 中缺少 BDUSS 字段，请从已登录的 pan.baidu.com 页面复制完整的 Cookie 请求头")
		}
		if !strings.HasSuffix(cookies, ";") {
			cookies += ";" // 上游用正则 BDUSS=(.+?); 提取，必须带分号结尾
		}
		b, err = cfg.SetupUserByBDUSS("", "", stoken, cookies)
	case bduss != "":
		b, err = cfg.SetupUserByBDUSS(bduss, ptoken, stoken, "")
	default:
		return nil, errors.New("请填写 Cookies，或填写 BDUSS（可附带 STOKEN）")
	}
	if err != nil {
		return nil, err
	}
	if err := cfg.Save(); err != nil {
		return nil, fmt.Errorf("保存配置失败: %v", err)
	}
	return b, nil
}

func (s *Server) apiLogin(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Cookies string `json:"cookies"`
		BDUSS   string `json:"bduss"`
		PToken  string `json:"ptoken"`
		SToken  string `json:"stoken"`
	}
	if err := decodeBody(r, &req); err != nil {
		fail(w, err)
		return
	}
	cookies := strings.TrimSpace(req.Cookies)
	bduss := strings.TrimSpace(req.BDUSS)
	ptoken := strings.TrimSpace(req.PToken)
	stoken := strings.TrimSpace(req.SToken)

	s.opMu.Lock()
	defer s.opMu.Unlock()

	b, err := s.loginWithCookies(cookies, bduss, ptoken, stoken)
	if err != nil {
		logWarn("登录失败: %v", err)
		fail(w, fmt.Errorf("登录失败: %v", err))
		return
	}
	logInfo("登录成功: %s (UID %d)", b.Name, b.UID)
	s.refreshConfig()
	s.lsCache.invalidate() // 账号切换后目录缓存不可复用
	s.bus.publish("state", nil)
	ok(w, map[string]any{"uid": b.UID, "name": b.Name})
}

func (s *Server) apiLogout(w http.ResponseWriter, r *http.Request) {
	var req struct {
		UID uint64 `json:"uid"`
	}
	if err := decodeBody(r, &req); err != nil {
		fail(w, err)
		return
	}
	s.opMu.Lock()
	defer s.opMu.Unlock()
	cfg := pcsconfig.Config
	uid := req.UID
	if uid == 0 {
		uid = cfg.ActiveUser().UID
	}
	if uid == 0 {
		fail(w, errors.New("当前没有登录任何帐号"))
		return
	}
	u, err := cfg.DeleteUser(&pcsconfig.BaiduBase{UID: uid})
	if err != nil {
		fail(w, fmt.Errorf("退出失败: %v", err))
		return
	}
	if err := cfg.Save(); err != nil {
		logWarn("退出帐号后保存配置失败: %v", err)
	}
	s.refreshConfig()
	s.lsCache.invalidate()
	// 分享解析会话里缓存了 bdstoken / 分享页 cookie，属于账号维度；
	// 退出账号后必须清掉，否则下一次转存会拿旧账号的会话去请求。
	s.shares.clear()
	s.bus.publish("state", nil)
	logInfo("退出帐号: %s", u.Name)
	ok(w, map[string]any{"name": u.Name})
}

func (s *Server) apiSu(w http.ResponseWriter, r *http.Request) {
	var req struct {
		UID uint64 `json:"uid"`
	}
	if err := decodeBody(r, &req); err != nil {
		fail(w, err)
		return
	}
	s.opMu.Lock()
	defer s.opMu.Unlock()
	cfg := pcsconfig.Config
	u, err := cfg.SwitchUser(&pcsconfig.BaiduBase{UID: req.UID})
	if err != nil {
		fail(w, fmt.Errorf("切换失败: %v", err))
		return
	}
	if err := cfg.Save(); err != nil {
		logWarn("切换帐号后保存配置失败: %v", err)
	}
	s.refreshConfig()
	s.lsCache.invalidate()
	// 同上：切号后旧账号的分享会话（bdstoken / cookie）不能继续用，
	// 否则会把分享转到上一个账号名下或直接被服务端判为非法。
	s.shares.clear()
	s.bus.publish("state", nil)
	logInfo("切换帐号: %s (UID %d)", u.Name, u.UID)
	ok(w, map[string]any{"uid": u.UID, "name": u.Name})
}

func (s *Server) apiMkdir(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Path string `json:"path"`
	}
	if err := decodeBody(r, &req); err != nil {
		fail(w, err)
		return
	}
	pcs, err := requireLogin()
	if err != nil {
		fail(w, err)
		return
	}
	dir := cleanRemotePath(req.Path)
	if dir == "/" {
		fail(w, errors.New("目录名无效"))
		return
	}
	if e := pcs.Mkdir(dir); e != nil {
		fail(w, errors.New(e.Error()))
		return
	}
	ok(w, map[string]any{"path": dir})
}

func (s *Server) apiRemove(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Paths []string `json:"paths"`
	}
	if err := decodeBody(r, &req); err != nil {
		fail(w, err)
		return
	}
	pcs, err := requireLogin()
	if err != nil {
		fail(w, err)
		return
	}
	paths := make([]string, 0, len(req.Paths))
	for _, p := range req.Paths {
		c := cleanRemotePath(p)
		if c == "/" {
			fail(w, errors.New("不能删除根目录"))
			return
		}
		paths = append(paths, c)
	}
	if len(paths) == 0 {
		fail(w, errors.New("请选择要删除的文件或文件夹"))
		return
	}
	if e := pcs.Remove(paths...); e != nil {
		fail(w, errors.New(e.Error()))
		return
	}
	ok(w, map[string]any{"removed": len(paths)})
}

func (s *Server) apiRename(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Path    string `json:"path"`
		NewName string `json:"newName"`
	}
	if err := decodeBody(r, &req); err != nil {
		fail(w, err)
		return
	}
	pcs, err := requireLogin()
	if err != nil {
		fail(w, err)
		return
	}
	src := cleanRemotePath(req.Path)
	name := strings.TrimSpace(req.NewName)
	if src == "/" {
		fail(w, errors.New("不能重命名根目录"))
		return
	}
	if name == "" || name == "." || name == ".." || strings.ContainsAny(name, `/\`) {
		fail(w, errors.New("新名称无效，不能包含 / 或 \\"))
		return
	}
	dst := path.Join(path.Dir(src), name)
	if dst == src {
		ok(w, map[string]any{"path": src})
		return
	}
	if e := pcs.Rename(src, dst); e != nil {
		fail(w, errors.New(e.Error()))
		return
	}
	ok(w, map[string]any{"path": dst})
}

func (s *Server) apiCpMv(w http.ResponseWriter, r *http.Request, isCopy bool) {
	var req struct {
		Paths []string `json:"paths"`
		To    string   `json:"to"`
	}
	if err := decodeBody(r, &req); err != nil {
		fail(w, err)
		return
	}
	pcs, err := requireLogin()
	if err != nil {
		fail(w, err)
		return
	}
	dest := cleanRemotePath(req.To)
	if len(req.Paths) == 0 {
		fail(w, errors.New("请选择要操作的文件或文件夹"))
		return
	}
	items := make([]*baidupcs.CpMvJSON, 0, len(req.Paths))
	for _, p := range req.Paths {
		src := cleanRemotePath(p)
		if src == "/" {
			fail(w, errors.New("不能操作根目录"))
			return
		}
		if src == dest {
			fail(w, errors.New("源目录与目标目录相同"))
			return
		}
		if !isCopy && strings.HasPrefix(dest+"/", src+"/") {
			fail(w, errors.New("不能把文件夹移动到它自己的子目录中"))
			return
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
		fail(w, errors.New(e.Error()))
		return
	}
	ok(w, map[string]any{"count": len(items)})
}

func (s *Server) apiShare(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Paths    []string `json:"paths"`
		Pwd      string   `json:"pwd"`
		Period   int      `json:"period"`
		Combined bool     `json:"combined"`
	}
	if err := decodeBody(r, &req); err != nil {
		fail(w, err)
		return
	}
	pcs, err := requireLogin()
	if err != nil {
		fail(w, err)
		return
	}
	paths := make([]string, 0, len(req.Paths))
	for _, p := range req.Paths {
		paths = append(paths, cleanRemotePath(p))
	}
	if len(paths) == 0 {
		fail(w, errors.New("请选择要分享的文件或文件夹"))
		return
	}
	pwd := strings.TrimSpace(req.Pwd)
	if pwd != "" && len(pwd) != 4 {
		fail(w, errors.New("提取码必须为 4 位字符（留空则自动生成）"))
		return
	}
	if req.Period < 0 {
		fail(w, errors.New("有效期天数不能为负数"))
		return
	}
	shared, pcsErr := pcs.ShareSet(paths, &baidupcs.ShareOption{Password: pwd, Period: req.Period, IsCombined: req.Combined})
	if pcsErr != nil {
		fail(w, errors.New(pcsErr.Error()))
		return
	}
	if shared == nil {
		fail(w, errors.New("分享失败：未返回分享信息"))
		return
	}
	fullLink := shared.Link
	text := fmt.Sprintf("链接: %s 提取码: %s", shared.Link, shared.Pwd)
	if shared.Pwd != "" {
		fullLink = shared.Link + "?pwd=" + shared.Pwd
		text = fmt.Sprintf("链接: %s?pwd=%s", shared.Link, shared.Pwd)
	}
	ok(w, map[string]any{
		"shareId": shared.ShareID, "link": shared.Link, "pwd": shared.Pwd,
		"fullLink": fullLink, "text": text,
	})
}

func (s *Server) apiShareList(w http.ResponseWriter, r *http.Request) {
	pcs, err := requireLogin()
	if err != nil {
		fail(w, err)
		return
	}
	page := 1
	if p := r.URL.Query().Get("page"); p != "" {
		if n, e := parseInt(p); e == nil && n > 0 {
			page = n
		}
	}
	records, pcsErr := pcs.ShareList(page)
	if pcsErr != nil {
		fail(w, errors.New(pcsErr.Error()))
		return
	}
	items := make([]map[string]any, 0, len(records))
	for _, rec := range records {
		if rec == nil {
			continue
		}
		valid := ""
		expired := false
		switch {
		case rec.ExpireType == -1:
			valid, expired = "已过期", true
		case rec.ExpireTime == 0:
			valid = "永久有效"
		default:
			valid = time.Unix(time.Now().Unix()+rec.ExpireTime, 0).Format("2006-01-02 15:04:05") + " 到期"
		}
		pwd := rec.Passwd
		if rec.Public == 0 && rec.ExpireType != -1 && pwd == "" {
			if info, e := pcs.ShareSURLInfo(rec.ShareID); e == nil && info != nil {
				pwd = strings.TrimSpace(info.Pwd)
			}
		}
		items = append(items, map[string]any{
			"shareId": rec.ShareID, "link": rec.Shortlink, "pwd": pwd, "path": rec.TypicalPath,
			"valid": valid, "expired": expired, "views": rec.ViewCount,
		})
	}
	ok(w, map[string]any{"page": page, "items": items})
}

// flexID 允许前端用 JSON 字符串传递 64 位 ID（避免 JS 数字精度丢失），同时兼容数字。
type flexID int64

func (f *flexID) UnmarshalJSON(data []byte) error {
	s := strings.TrimSpace(string(data))
	s = strings.Trim(s, `"`)
	if s == "" || s == "null" {
		return errors.New("无效的 ID")
	}
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return fmt.Errorf("无效的 ID: %s", s)
	}
	*f = flexID(n)
	return nil
}

// ---------- 离线下载（百度网盘云端任务） ----------

var offlineStatusText = map[int]string{
	0: "下载成功", 1: "进行中", 2: "系统错误", 3: "资源不存在",
	4: "下载超时", 5: "下载失败", 6: "空间不足", 7: "已取消",
}

type offlineTask struct {
	TaskID       int64  `json:"taskId"`
	Status       int    `json:"status"`
	StatusText   string `json:"statusText"`
	FileSize     int64  `json:"fileSize"`
	FinishedSize int64  `json:"finishedSize"`
	CreateTime   int64  `json:"createTime"`
	SavePath     string `json:"savePath"`
	SourceURL    string `json:"sourceUrl"`
	TaskName     string `json:"taskName"`
}

func (s *Server) apiOfflineList(w http.ResponseWriter, _ *http.Request) {
	pcs, err := requireLogin()
	if err != nil {
		fail(w, err)
		return
	}
	cl, pcsErr := pcs.CloudDlListTask()
	if pcsErr != nil {
		fail(w, errors.New(pcsErr.Error()))
		return
	}
	items := make([]offlineTask, 0, len(cl))
	active := false // 是否仍有进行中的离线任务（status==1）
	for _, t := range cl {
		if t == nil {
			continue
		}
		text := t.StatusText
		if text == "" {
			text = offlineStatusText[t.Status]
		}
		if t.Status == 1 {
			active = true
		}
		items = append(items, offlineTask{
			TaskID:       t.TaskID,
			Status:       t.Status,
			StatusText:   text,
			FileSize:     t.FileSize,
			FinishedSize: t.FinishedSize,
			CreateTime:   t.CreateTime,
			SavePath:     t.SavePath,
			SourceURL:    t.SourceURL,
			TaskName:     t.TaskName,
		})
	}
	// 进行中 → 全部收尾：离线文件已落地到网盘目录，主动失效目录缓存，避免前端短 TTL 内看到旧列表。
	if wasActive := s.offlineActive.Swap(active); wasActive && !active {
		s.lsCache.invalidate()
	}
	ok(w, map[string]any{"items": items})
}

func (s *Server) apiOfflineAdd(w http.ResponseWriter, r *http.Request) {
	var req struct {
		URLs []string `json:"urls"`
		Dir  string   `json:"dir"`
	}
	if err := decodeBody(r, &req); err != nil {
		fail(w, err)
		return
	}
	pcs, err := requireLogin()
	if err != nil {
		fail(w, err)
		return
	}
	dir := cleanRemotePath(req.Dir)
	if dir == "" {
		dir = "/"
	}
	urls := make([]string, 0, len(req.URLs))
	for _, u := range req.URLs {
		if u = strings.TrimSpace(u); u != "" {
			urls = append(urls, u)
		}
	}
	if len(urls) == 0 {
		fail(w, errors.New("请填写要离线下载的地址"))
		return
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
		fail(w, errors.New(strings.Join(errs, "; ")))
		return
	}
	ok(w, map[string]any{"added": added, "errors": errs})
}

func (s *Server) apiOfflineCancel(w http.ResponseWriter, r *http.Request) {
	var req struct {
		IDs []flexID `json:"ids"`
	}
	if err := decodeBody(r, &req); err != nil {
		fail(w, err)
		return
	}
	pcs, err := requireLogin()
	if err != nil {
		fail(w, err)
		return
	}
	if len(req.IDs) == 0 {
		fail(w, errors.New("缺少离线任务 ID"))
		return
	}
	errs := []string{}
	for _, id := range req.IDs {
		if e := pcs.CloudDlCancelTask(int64(id)); e != nil {
			errs = append(errs, e.Error())
		}
	}
	if len(errs) == len(req.IDs) {
		fail(w, errors.New(strings.Join(errs, "; ")))
		return
	}
	ok(w, map[string]any{"canceled": len(req.IDs) - len(errs), "errors": errs})
}

func (s *Server) apiOfflineDelete(w http.ResponseWriter, r *http.Request) {
	var req struct {
		IDs []flexID `json:"ids"`
	}
	if err := decodeBody(r, &req); err != nil {
		fail(w, err)
		return
	}
	pcs, err := requireLogin()
	if err != nil {
		fail(w, err)
		return
	}
	if len(req.IDs) == 0 {
		fail(w, errors.New("缺少离线任务 ID"))
		return
	}
	errs := []string{}
	for _, id := range req.IDs {
		if e := pcs.CloudDlDeleteTask(int64(id)); e != nil {
			errs = append(errs, e.Error())
		}
	}
	if len(errs) == len(req.IDs) {
		fail(w, errors.New(strings.Join(errs, "; ")))
		return
	}
	ok(w, map[string]any{"deleted": len(req.IDs) - len(errs), "errors": errs})
}

func (s *Server) apiShareCancel(w http.ResponseWriter, r *http.Request) {
	var req struct {
		IDs []flexID `json:"ids"`
	}
	if err := decodeBody(r, &req); err != nil {
		fail(w, err)
		return
	}
	pcs, err := requireLogin()
	if err != nil {
		fail(w, err)
		return
	}
	if len(req.IDs) == 0 {
		fail(w, errors.New("缺少要取消的分享 ID"))
		return
	}
	ids := make([]int64, 0, len(req.IDs))
	for _, id := range req.IDs {
		ids = append(ids, int64(id))
	}
	if e := pcs.ShareCancel(ids); e != nil {
		fail(w, errors.New(e.Error()))
		return
	}
	ok(w, map[string]any{"canceled": len(ids)})
}

func (s *Server) apiRecycleList(w http.ResponseWriter, r *http.Request) {
	pcs, err := requireLogin()
	if err != nil {
		fail(w, err)
		return
	}
	page := 1
	if p := r.URL.Query().Get("page"); p != "" {
		if n, e := parseInt(p); e == nil && n > 0 {
			page = n
		}
	}
	list, pcsErr := pcs.RecycleList(page)
	if pcsErr != nil {
		fail(w, errors.New(pcsErr.Error()))
		return
	}
	items := make([]map[string]any, 0, len(list))
	for _, f := range list {
		if f == nil {
			continue
		}
		sizeText := "-"
		if f.Isdir != 1 {
			sizeText = converter.ConvertFileSize(f.Size, 2)
		}
		left := f.LeftTime
		leftText := ""
		switch {
		case left >= 86400:
			leftText = fmt.Sprintf("%d 天", left/86400)
		case left >= 3600:
			leftText = fmt.Sprintf("%d 小时", left/3600)
		case left > 0:
			leftText = fmt.Sprintf("%d 分钟", left/60)
		}
		items = append(items, map[string]any{
			"fsId": f.FsID, "name": f.Filename, "path": f.Path, "isDir": f.Isdir == 1,
			"size": f.Size, "sizeText": sizeText, "mtime": f.Mtime,
			"mtimeText": pcstime.FormatTime(f.Mtime), "left": left, "leftText": leftText,
		})
	}
	ok(w, map[string]any{"page": page, "items": items})
}

func decodeIDList(r *http.Request) ([]int64, error) {
	var req struct {
		IDs []flexID `json:"ids"`
	}
	if err := decodeBody(r, &req); err != nil {
		return nil, err
	}
	if len(req.IDs) == 0 {
		return nil, errors.New("未选择任何项目")
	}
	ids := make([]int64, 0, len(req.IDs))
	for _, id := range req.IDs {
		ids = append(ids, int64(id))
	}
	return ids, nil
}

func (s *Server) apiRecycleRestore(w http.ResponseWriter, r *http.Request) {
	ids, err := decodeIDList(r)
	if err != nil {
		fail(w, err)
		return
	}
	pcs, err := requireLogin()
	if err != nil {
		fail(w, err)
		return
	}
	restored, pcsErr := pcs.RecycleRestore(ids...)
	if pcsErr != nil {
		fail(w, errors.New(pcsErr.Error()))
		return
	}
	ok(w, map[string]any{"restored": len(restored)})
}

func (s *Server) apiRecycleDelete(w http.ResponseWriter, r *http.Request) {
	ids, err := decodeIDList(r)
	if err != nil {
		fail(w, err)
		return
	}
	pcs, err := requireLogin()
	if err != nil {
		fail(w, err)
		return
	}
	if e := pcs.RecycleDelete(ids...); e != nil {
		fail(w, errors.New(e.Error()))
		return
	}
	ok(w, map[string]any{"deleted": len(ids)})
}

func (s *Server) apiRecycleClear(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Confirm bool `json:"confirm"`
	}
	if err := decodeBody(r, &req); err != nil {
		fail(w, err)
		return
	}
	if !req.Confirm {
		fail(w, errors.New("该操作不可恢复，请确认后再执行"))
		return
	}
	pcs, err := requireLogin()
	if err != nil {
		fail(w, err)
		return
	}
	n, pcsErr := pcs.RecycleClear()
	if pcsErr != nil {
		fail(w, errors.New(pcsErr.Error()))
		return
	}
	ok(w, map[string]any{"cleared": n})
}

// ---------- 配置 ----------

type configPayload struct {
	SaveDir           *string `json:"saveDir"`
	MaxParallel       *int    `json:"maxParallel"`
	MaxUploadParallel *int    `json:"maxUploadParallel"`
	MaxDownloadLoad   *int    `json:"maxDownloadLoad"`
	MaxUploadLoad     *int    `json:"maxUploadLoad"`
	MaxTransferLoad   *int    `json:"maxTransferLoad"`
	MaxDownloadRateKB *int64  `json:"maxDownloadRateKB"`
	MaxUploadRateKB   *int64  `json:"maxUploadRateKB"`
	CacheSize         *int    `json:"cacheSize"`
	UPolicy           *string `json:"uPolicy"`
	NoCheck           *bool   `json:"noCheck"`
	IgnoreIllegal     *bool   `json:"ignoreIllegal"`
	Proxy             *string `json:"proxy"`
	ClipWatch         *bool   `json:"clipWatch"`
	GuiTheme          *string `json:"guiTheme"`
	GuiAutoRetry      *int    `json:"guiAutoRetry"`
	GuiIdleExit       *int    `json:"guiIdleExit"`
}

func configView(snap configSnapshot) map[string]any {
	return map[string]any{
		"saveDir":           snap.SaveDir,
		"maxParallel":       snap.MaxParallel,
		"maxUploadParallel": snap.MaxUploadParallel,
		"maxDownloadLoad":   snap.MaxDownloadLoad,
		"maxUploadLoad":     snap.MaxUploadLoad,
		"maxTransferLoad":   snap.MaxTransferLoad,
		"maxDownloadRateKB": snap.MaxDownloadRate / 1024,
		"maxUploadRateKB":   snap.MaxUploadRate / 1024,
		"cacheSize":         snap.CacheSize,
		"uPolicy":           snap.UPolicy,
		"noCheck":           snap.NoCheck,
		"ignoreIllegal":     snap.IgnoreIllegal,
		"proxy":             snap.Proxy,
		"clipWatch":         snap.ClipWatch,
		"guiTheme":          snap.GuiTheme,
		"guiAutoRetry":      snap.GuiAutoRetry,
		"guiIdleExit":       snap.GuiIdleExit,
		"configDir":         pcsconfig.GetConfigDir(),
		"appid":             snap.AppID,
	}
}

func (s *Server) apiAvatar(w http.ResponseWriter, _ *http.Request) {
	pcs, err := requireLogin()
	if err != nil {
		fail(w, err)
		return
	}
	ok(w, map[string]any{"avatar": fetchAvatarURL(pcs)})
}

func (s *Server) apiConfigGet(w http.ResponseWriter, _ *http.Request) {
	ok(w, configView(s.snapshot()))
}

func (s *Server) apiConfigSet(w http.ResponseWriter, r *http.Request) {
	var req configPayload
	if err := decodeBody(r, &req); err != nil {
		fail(w, err)
		return
	}
	s.opMu.Lock()
	defer s.opMu.Unlock()
	cfg := pcsconfig.Config

	if req.SaveDir != nil {
		v := strings.TrimSpace(*req.SaveDir)
		if v == "" || !filepath.IsAbs(v) {
			fail(w, errors.New("下载保存目录必须是绝对路径，例如 D:\\Downloads"))
			return
		}
		cfg.SaveDir = filepath.Clean(v)
	}
	if req.MaxParallel != nil {
		if *req.MaxParallel < 1 || *req.MaxParallel > 128 {
			fail(w, errors.New("下载最大并发量需在 1-128 之间"))
			return
		}
		cfg.MaxParallel = *req.MaxParallel
	}
	if req.MaxUploadParallel != nil {
		if *req.MaxUploadParallel < 1 || *req.MaxUploadParallel > 128 {
			fail(w, errors.New("上传单文件并发量需在 1-128 之间"))
			return
		}
		cfg.MaxUploadParallel = *req.MaxUploadParallel
	}
	if req.MaxDownloadLoad != nil {
		if *req.MaxDownloadLoad < 1 || *req.MaxDownloadLoad > 64 {
			fail(w, errors.New("同时下载文件数需在 1-64 之间"))
			return
		}
		cfg.MaxDownloadLoad = *req.MaxDownloadLoad
	}
	if req.MaxUploadLoad != nil {
		if *req.MaxUploadLoad < 1 || *req.MaxUploadLoad > 64 {
			fail(w, errors.New("同时上传文件数需在 1-64 之间"))
			return
		}
		cfg.MaxUploadLoad = *req.MaxUploadLoad
	}
	if req.MaxTransferLoad != nil {
		// 转存并发上限 5：再高会明显提高被百度风控（验证码 / errno 12）的概率
		if *req.MaxTransferLoad < 1 || *req.MaxTransferLoad > 5 {
			fail(w, errors.New("转存并发数需在 1-5 之间"))
			return
		}
		cfg.MaxTransferLoad = *req.MaxTransferLoad
	}
	if req.MaxDownloadRateKB != nil {
		if *req.MaxDownloadRateKB < 0 || *req.MaxDownloadRateKB > 1<<40 {
			fail(w, errors.New("下载限速超出范围"))
			return
		}
		cfg.MaxDownloadRate = *req.MaxDownloadRateKB * 1024
	}
	if req.MaxUploadRateKB != nil {
		if *req.MaxUploadRateKB < 0 || *req.MaxUploadRateKB > 1<<40 {
			fail(w, errors.New("上传限速超出范围"))
			return
		}
		cfg.MaxUploadRate = *req.MaxUploadRateKB * 1024
	}
	if req.CacheSize != nil {
		if *req.CacheSize < 1024 || *req.CacheSize > 1<<30 {
			fail(w, errors.New("下载缓存需在 1024-1073741824 之间"))
			return
		}
		cfg.CacheSize = *req.CacheSize
	}
	if req.UPolicy != nil {
		switch *req.UPolicy {
		case "skip", "overwrite", "rsync":
			cfg.UPolicy = *req.UPolicy
		default:
			fail(w, errors.New("同名文件策略只能是 skip / overwrite / rsync"))
			return
		}
	}
	if req.NoCheck != nil {
		cfg.NoCheck = *req.NoCheck
	}
	if req.IgnoreIllegal != nil {
		cfg.IgnoreIllegal = *req.IgnoreIllegal
	}
	if req.Proxy != nil {
		cfg.Proxy = strings.TrimSpace(*req.Proxy)
	}
	if req.ClipWatch != nil {
		cfg.ClipWatch = *req.ClipWatch
	}
	if req.GuiTheme != nil {
		switch strings.TrimSpace(*req.GuiTheme) {
		case "system", "light", "dark":
			cfg.GuiTheme = strings.TrimSpace(*req.GuiTheme)
		default:
			fail(w, errors.New("界面主题只能是 system / light / dark"))
			return
		}
	}
	if req.GuiAutoRetry != nil {
		if *req.GuiAutoRetry < 0 || *req.GuiAutoRetry > 3 {
			fail(w, errors.New("自动重试次数需在 0-3 之间（0 关闭）"))
			return
		}
		cfg.GuiAutoRetry = *req.GuiAutoRetry
	}
	if req.GuiIdleExit != nil {
		if *req.GuiIdleExit < 0 || *req.GuiIdleExit > 1440 {
			fail(w, errors.New("空闲退出阈值需在 0-1440 分钟之间（0 不自动退出）"))
			return
		}
		cfg.GuiIdleExit = *req.GuiIdleExit
	}
	if err := cfg.Save(); err != nil {
		fail(w, fmt.Errorf("保存配置失败: %v", err))
		return
	}
	s.refreshConfig() // 配置变更后重建只读快照
	ok(w, configView(s.snapshot()))
}

// ---------- 系统集成 ----------

func (s *Server) apiPick(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Mode  string `json:"mode"` // files / folder
		Title string `json:"title"`
	}
	if err := decodeBody(r, &req); err != nil {
		fail(w, err)
		return
	}
	title := req.Title
	switch req.Mode {
	case "files":
		if title == "" {
			title = "选择要上传的文件"
		}
		paths, err := pickFiles(title, true)
		if err != nil {
			fail(w, err)
			return
		}
		ok(w, map[string]any{"paths": paths})
	case "folder":
		if title == "" {
			title = "选择文件夹"
		}
		p, err := pickFolder(title)
		if err != nil {
			fail(w, err)
			return
		}
		paths := []string{}
		if p != "" {
			paths = append(paths, p)
		}
		ok(w, map[string]any{"paths": paths})
	default:
		fail(w, errors.New("不支持的对话框类型"))
	}
}

// apiUploadStage 浏览器拖拽文件先暂存到本地配置目录 gui_stage/<时间戳>/，
// 再把得到的本地路径交给现有上传流程（浏览器 File 对象拿不到本机绝对路径）。
func (s *Server) apiUploadStage(w http.ResponseWriter, r *http.Request) {
	// maxMemory 只决定"多少字节留在内存、超出部分落到系统临时文件"，不是总量上限：
	// 原来传 512MB 意味着一个 300MB 文件整段读进内存，多文件拖拽直接顶爆堆。
	// 压到 8MB 后所有文件都走临时文件，峰值内存与文件大小解耦。
	if err := r.ParseMultipartForm(8 << 20); err != nil {
		fail(w, fmt.Errorf("文件过大或解析失败: %v", err))
		return
	}
	// multipart 临时文件不会随请求结束自动删除，必须显式清理，否则每次拖拽都会在
	// 系统临时目录留下一整份副本（GB 级文件反复拖拽会把磁盘吃满）。
	defer func() {
		if r.MultipartForm != nil {
			_ = r.MultipartForm.RemoveAll()
		}
	}()
	base := filepath.Join(pcsconfig.GetConfigDir(), "gui_stage", fmt.Sprintf("%d", time.Now().UnixNano()))
	if err := os.MkdirAll(base, 0o700); err != nil {
		fail(w, err)
		return
	}
	seen := map[string]bool{}
	paths := []string{}
	for _, fh := range r.MultipartForm.File["files"] {
		rel := strings.ReplaceAll(fh.Filename, "\\", "/")
		rel = strings.TrimPrefix(rel, "/")
		clean := filepath.Clean(filepath.Join(base, rel))
		if !strings.HasPrefix(clean, base) {
			fail(w, fmt.Errorf("非法文件路径"))
			return
		}
		if err := os.MkdirAll(filepath.Dir(clean), 0o700); err != nil {
			fail(w, err)
			return
		}
		src, err := fh.Open()
		if err != nil {
			fail(w, err)
			return
		}
		dst, err := os.OpenFile(clean, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
		if err != nil {
			_ = src.Close()
			fail(w, err)
			return
		}
		n, err := io.Copy(dst, src)
		_ = dst.Close()
		_ = src.Close()
		if err != nil {
			fail(w, err)
			return
		}
		if n == 0 || seen[clean] {
			continue
		}
		seen[clean] = true
		paths = append(paths, clean)
	}
	ok(w, map[string]any{"paths": paths})
}

func (s *Server) apiOpenPath(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Path string `json:"path"`
	}
	_ = decodeBody(r, &req)
	p := strings.TrimSpace(req.Path)
	if p == "" {
		snap := s.snapshot()
		if snap.ActiveUID != 0 {
			p = snap.ActiveSavePath
		} else {
			p = snap.SaveDir
		}
	}
	if err := openFolder(p); err != nil {
		fail(w, fmt.Errorf("打开目录失败: %v", err))
		return
	}
	ok(w, map[string]any{"path": p})
}

// apiOpenLogDir 打开配置目录（日志文件 gui.log 所在目录）
func (s *Server) apiOpenLogDir(w http.ResponseWriter, _ *http.Request) {
	dir := pcsconfig.GetConfigDir()
	if err := openFolder(dir); err != nil {
		fail(w, fmt.Errorf("打开日志目录失败: %v", err))
		return
	}
	ok(w, map[string]any{"path": dir, "logFile": logPath()})
}
