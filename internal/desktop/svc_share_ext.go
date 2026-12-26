package desktop

// 外链分享：解析授权 → 浏览分享目录 → 勾选转存。
//
// 一次解析拿到 shareid / share_uk / bdstoken / randsk，缓存在内存（TTL 10 分钟），
// 列目录、钻取、转存复用同一份会话；页面只拉一遍。口径搬自旧版 pcsgui/share.go。
// 转存后接着下载不在本批（需接本地传输任务引擎），转存成功后回文件列表下载。

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"path"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/qjfoidnh/BaiduPCS-Go/baidupcs"
)

const (
	shareSessionTTL   = 10 * time.Minute
	floodRetryMax     = 3
	shareListPageSize = 100
)

// shareLinkRe 匹配普通分享短链，可带 ?pwd= 提取码。
var shareLinkRe = regexp.MustCompile(`(https?://pan\.baidu\.com/s/[0-9A-Za-z_-]+)(?:\?pwd=([0-9A-Za-z]{4}))?`)

// shareSession 一次成功解析后的分享会话。
type shareSession struct {
	key      string // 缓存键：feature + 提取码
	feature  string // 分享短链标识（带前导 1）
	shareID  string
	shareUK  string
	bdsToken string
	randSK   string // verify 成功后的访问口令，后续请求靠 cookie 携带
	referer  string
	link     string
	at       time.Time
}

// shareSessionStore 会话内存缓存（进程内，不落盘）。
type shareSessionStore struct {
	mu sync.Mutex
	m  map[string]*shareSession
}

func newShareSessionStore() *shareSessionStore {
	return &shareSessionStore{m: make(map[string]*shareSession)}
}

func (st *shareSessionStore) put(s *shareSession) {
	st.mu.Lock()
	st.m[s.key] = s
	st.mu.Unlock()
}

func (st *shareSessionStore) get(key string) (*shareSession, bool) {
	st.mu.Lock()
	defer st.mu.Unlock()
	s, ok := st.m[key]
	if !ok {
		return nil, false
	}
	if time.Since(s.at) > shareSessionTTL {
		delete(st.m, key)
		return nil, false
	}
	return s, true
}

func (st *shareSessionStore) drop(key string) {
	st.mu.Lock()
	delete(st.m, key)
	st.mu.Unlock()
}

// shareSessions 包级会话单例。
var shareSessions = newShareSessionStore()

// ensuredDirs 本进程内已确认存在的网盘目录（跳过重复 Mkdir）。
var (
	ensuredDirsMu sync.Mutex
	ensuredDirs   = map[string]time.Time{}
)

// normalizeShareLink 从整段文本取出规范链接、短链标识与提取码。
func normalizeShareLink(raw, pwd string) (link, feature, code string, err error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", "", "", errors.New("请输入分享链接")
	}
	link = raw
	if m := shareLinkRe.FindStringSubmatch(raw); len(m) >= 2 {
		link = m[1]
		if len(m) == 3 && m[2] != "" && strings.TrimSpace(pwd) == "" {
			pwd = m[2]
		}
	}
	parsed, perr := url.Parse(link)
	if perr != nil {
		return "", "", "", errors.New("链接格式非法")
	}
	if strings.Contains(link, "bdlink=") {
		return "", "", "", errors.New("秒传链接已不再被支持，请使用普通分享链接")
	}
	if !strings.Contains(link, "pan.baidu.com/") {
		return "", "", "", errors.New("这不是百度网盘分享链接")
	}
	feature = path.Base(strings.TrimSuffix(parsed.Path, "/"))
	if feature == "init" {
		feature = "1" + parsed.Query().Get("surl")
	}
	code = strings.TrimSpace(pwd)
	if code == "" {
		code = parsed.Query().Get("pwd")
	}
	if len(feature) > 23 || !strings.HasPrefix(feature, "1") || len(code) != 4 {
		return "", "", "", errors.New("链接地址或提取码非法（普通分享链接形如 https://pan.baidu.com/s/1xxxx，提取码 4 位）")
	}
	return link, feature, code, nil
}

// shareSessionOf 解析（或复用缓存）分享会话。
func shareSessionOf(link, pwd string) (*shareSession, error) {
	l, feature, code, err := normalizeShareLink(link, pwd)
	if err != nil {
		return nil, err
	}
	key := feature + "|" + code
	if sess, ok := shareSessions.get(key); ok {
		return sess, nil
	}

	pcs, err := requireLogin()
	if err != nil {
		return nil, err
	}
	tokens := pcs.AccessSharePage(feature, true)
	if tokens["ErrMsg"] != "0" {
		return nil, errors.New(tokens["ErrMsg"])
	}

	verifyURL := pcs.GenerateShareQueryURL("verify", map[string]string{
		"shareid":    tokens["shareid"],
		"time":       strconv.Itoa(int(time.Now().UnixMilli())),
		"clienttype": "1",
		"uk":         tokens["share_uk"],
	}).String()
	res := pcs.PostShareQuery(verifyURL, l, map[string]string{
		"pwd":       code,
		"vcode":     "null",
		"vcode_str": "null",
		"bdstoken":  tokens["bdstoken"],
	})
	if res["ErrMsg"] != "0" {
		return nil, errors.New(res["ErrMsg"])
	}
	// verify 响应 Set-Cookie: BDCLND=<randsk>，同步进内建 cookiejar 后，后续 list/transfer 才被授权。
	pcs.UpdatePCSCookies(true)

	sess := &shareSession{
		key:      key,
		feature:  feature,
		shareID:  tokens["shareid"],
		shareUK:  tokens["share_uk"],
		bdsToken: tokens["bdstoken"],
		randSK:   res["randsk"],
		referer:  "https://pan.baidu.com/s/" + feature,
		link:     l,
		at:       time.Now(),
	}
	shareSessions.put(sess)
	return sess, nil
}

// shareListDir 列出分享内某一层目录。dir 空或 "/" 为根目录。
func shareListDir(sess *shareSession, dir string, page int) ([]baidupcs.ShareEntry, bool, error) {
	pcs, err := requireLogin()
	if err != nil {
		return nil, false, err
	}
	if page < 1 {
		page = 1
	}
	params := map[string]string{
		"bdstoken":   sess.bdsToken,
		"web":        "5",
		"app_id":     baidupcs.PanAppID,
		"channel":    "chunlei",
		"clienttype": "0",
		"shorturl":   sess.feature[1:],
		"page":       strconv.Itoa(page),
		"num":        strconv.Itoa(shareListPageSize),
	}
	if strings.TrimSpace(dir) == "" || dir == "/" {
		params["root"] = "1"
	} else {
		params["root"] = "0"
		params["dir"] = cleanRemotePath(dir)
	}
	listURL := pcs.GenerateShareQueryURL("list", params).String()
	entries, errno, msg := pcs.ListShareDir(listURL)
	if errno != 0 {
		// 会话失效（提取码重置 / 分享取消），丢弃缓存下次重建。
		if errno == -9 || errno == 2 || errno == 105 {
			shareSessions.drop(sess.key)
		}
		return nil, false, errors.New(msg)
	}
	return entries, len(entries) >= shareListPageSize, nil
}

// ---------- 转存 ----------

// shareTransferSpec 一次转存所需信息。
type shareTransferSpec struct {
	Link    string   `json:"link"`
	Pwd     string   `json:"pwd"`
	Dir     string   `json:"dir"`
	FsIDs   []int64  `json:"fsIds"`
	Names   []string `json:"names"`
	Collect bool     `json:"collect"`
}

// buildTransferURL 构造 /share/transfer 请求地址（query 携带会话凭据）。
func buildTransferURL(sess *shareSession) string {
	u := &url.URL{
		Scheme: baidupcs.GetHTTPScheme(true),
		Host:   baidupcs.PanBaiduCom,
		Path:   "/share/transfer",
	}
	q := u.Query()
	q.Set("app_id", baidupcs.PanAppID)
	q.Set("channel", "chunlei")
	q.Set("clienttype", "0")
	q.Set("web", "1")
	q.Set("shareid", sess.shareID)
	q.Set("from", sess.shareUK)
	q.Set("bdstoken", sess.bdsToken)
	u.RawQuery = q.Encode()
	return u.String()
}

// isFloodErrno 可退避重试的限流 / 验证类错误码。
func isFloodErrno(errno int64) bool {
	switch errno {
	case 12, -6, 2, 9019:
		return true
	}
	return false
}

// isSessionStaleErrno 会话失效类错误码（丢缓存重建）。
func isSessionStaleErrno(errno int64) bool {
	switch errno {
	case -9, 105, 118, -33:
		return true
	}
	return false
}

// ensureRemoteDir 尽力保证目标目录存在；已建过或建失败都不阻断转存。
func ensureRemoteDir(pcs *baidupcs.BaiduPCS, dir string) {
	ensuredDirsMu.Lock()
	if at, ok := ensuredDirs[dir]; ok && time.Since(at) < 10*time.Minute {
		ensuredDirsMu.Unlock()
		return
	}
	ensuredDirsMu.Unlock()
	_ = pcs.Mkdir(dir)
	ensuredDirsMu.Lock()
	ensuredDirs[dir] = time.Now()
	ensuredDirsMu.Unlock()
}

// autoCollectName 多选整合子目录名。
func autoCollectName(names []string) string {
	if len(names) > 0 {
		if n := strings.TrimSpace(names[0]); n != "" {
			return strings.TrimSuffix(n, path.Ext(n)) + "等文件"
		}
	}
	return "分享转存_" + time.Now().Format("0102-1504")
}

// transferShare 执行转存；限流命中按 8s→16s→32s 退避重试，最多 3 次。
func transferShare(sess *shareSession, spec shareTransferSpec) (string, error) {
	pcs, err := requireLogin()
	if err != nil {
		return "", err
	}
	if len(spec.FsIDs) == 0 {
		return "", errors.New("请至少勾选一个要转存的文件")
	}
	target := cleanRemotePath(spec.Dir)
	if target == "/" || target == "" {
		target = "/我的转存"
	}
	if spec.Collect && len(spec.FsIDs) > 1 {
		target = path.Join(target, autoCollectName(spec.Names))
	}
	ensureRemoteDir(pcs, target)

	fsidList := "["
	for i, id := range spec.FsIDs {
		if i > 0 {
			fsidList += ","
		}
		fsidList += strconv.FormatInt(id, 10)
	}
	fsidList += "]"

	params := map[string]string{
		"fs_id":    fsidList,
		"path":     target,
		"referer":  sess.referer,
		"shareUrl": buildTransferURL(sess),
	}

	var lastMsg string
	for attempt := 0; attempt <= floodRetryMax; attempt++ {
		resp := pcs.GenerateRequestQuery("POST", params)
		if resp["ErrNo"] == "0" {
			if names := strings.TrimSpace(resp["filenames"]); names != "" {
				return names, nil
			}
			return resp["filename"], nil
		}
		lastMsg = resp["ErrMsg"]
		if lastMsg == "" {
			lastMsg = "转存失败"
		}
		errno, _ := strconv.ParseInt(resp["errno"], 10, 64)
		if isSessionStaleErrno(errno) {
			shareSessions.drop(sess.key)
			return "", errors.New(lastMsg + "（分享会话已失效，请重新解析）")
		}
		if !isFloodErrno(errno) || attempt == floodRetryMax {
			return "", errors.New(lastMsg)
		}
		wait := time.Duration(8<<attempt) * time.Second
		time.Sleep(wait)
	}
	return "", errors.New(lastMsg)
}

// ---------- 桥方法 ----------

// shareBrowseReq 解析 + 列目录请求。
type shareBrowseReq struct {
	Link string `json:"link"`
	Pwd  string `json:"pwd"`
	Dir  string `json:"dir"`
	Page int    `json:"page"`
}

// shareParse 解析分享并列出指定层目录（前端画勾选列表）。
func shareParse(_ context.Context, raw json.RawMessage) (any, error) {
	var req shareBrowseReq
	if len(raw) > 0 && string(raw) != "null" {
		if err := json.Unmarshal(raw, &req); err != nil {
			return nil, err
		}
	}
	if strings.TrimSpace(req.Link) == "" {
		return nil, errors.New("请输入分享链接")
	}
	sess, err := shareSessionOf(req.Link, strings.TrimSpace(req.Pwd))
	if err != nil {
		return nil, err
	}
	dir := cleanRemotePath(strings.TrimSpace(req.Dir))
	entries, hasMore, err := shareListDir(sess, dir, req.Page)
	if err != nil {
		return nil, err
	}
	if entries == nil {
		entries = []baidupcs.ShareEntry{}
	}
	return map[string]any{
		"dir":      dir,
		"entries":  entries,
		"hasMore":  hasMore,
		"shortUrl": sess.feature[1:],
	}, nil
}

// shareTransfer 解析会话后执行转存。
func shareTransfer(_ context.Context, raw json.RawMessage) (any, error) {
	var spec shareTransferSpec
	if len(raw) > 0 && string(raw) != "null" {
		if err := json.Unmarshal(raw, &spec); err != nil {
			return nil, err
		}
	}
	sess, err := shareSessionOf(spec.Link, strings.TrimSpace(spec.Pwd))
	if err != nil {
		return nil, err
	}
	names, err := transferShare(sess, spec)
	if err != nil {
		return nil, err
	}
	return map[string]any{"names": names}, nil
}
