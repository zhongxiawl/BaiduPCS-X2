package pcsgui

// 本文件是「分享链接」在 GUI 进程内的完整实现（解析 → 列目录 → 选择性转存 → 可选接着下载）。
//
// 为什么不再走子进程 + 上游 CLI（v4.5 的核心改造）：
//  1. 上游 RunShareTransfer 每次都要 fork 一个自身进程，进程冷启动、配置重读、
//     HTTP 连接池重建、TLS 重新握手，全部计入「转存很慢」；
//  2. 上游为了拿 bdstoken 会**拉两次完整分享页 HTML**（AccessSharePage 调两遍），
//     每遍 200~600KB，纯浪费；
//  3. 上游的 fs_id 只能全量转存或指定单个，做不到「让用户勾选其中几个」。
//
// 现在改为：解析一次分享拿到 shareid / share_uk / bdstoken / randsk，缓存在内存
// （TTL 10 分钟），列目录、子目录钻取、转存全部复用这份会话，页面只拉一遍。

import (
	"context"
	"errors"
	"fmt"
	"net/http"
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
	// shareSessionTTL 分享会话缓存有效期。同一链接在 10 分钟内反复浏览 / 转存，
	// 无需重新解析分享页；过期后重新走一遍解析。
	shareSessionTTL = 10 * time.Minute

	// floodRetryMax 触发百度限流后的最大重试次数（不含首次）
	floodRetryMax = 3

	// shareListPageSize 单次列目录请求条数上限（百度接口上限 100）
	shareListPageSize = 100
)

// shareLinkRe 从整段分享文本里提取规范链接与可能自带的提取码
var shareLinkRe = regexp.MustCompile(`(https?://pan\.baidu\.com/s/[0-9A-Za-z_-]+)(?:\?pwd=([0-9A-Za-z]{4}))?`)

// shareSession 一次成功解析后的分享会话。
// 这些字段都是后续「列目录 / 转存」必须回传的服务端凭据，缺一不可。
type shareSession struct {
	key      string // 缓存键：feature + 提取码
	feature  string // 形如 1AbCdEf...，分享页路径去掉前导斜杠
	shareID  string
	shareUK  string
	bdsToken string
	randSK   string // verify 成功后拿到的访问口令，后续请求靠 cookie 携带
	referer  string // 转存时服务端校验的来源页
	link     string // 用户原始链接（用于展示与缓存键稳定性）
	at       time.Time
}

// shareSessionStore 分享会话内存缓存（进程内，不落盘）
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

// get 取会话；过期即删除并视为未命中。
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

// drop 主动失效（转存被判过期等场景）
func (st *shareSessionStore) drop(key string) {
	st.mu.Lock()
	delete(st.m, key)
	st.mu.Unlock()
}

// clear 账号切换 / 退出登录时整体清空，避免用错账号的凭据
func (st *shareSessionStore) clear() {
	st.mu.Lock()
	st.m = make(map[string]*shareSession)
	st.mu.Unlock()
}

// ---------- 链接归一化 ----------

// normalizeShareLink 从用户粘贴的整段分享文本中取出规范链接、分享短链标识与提取码。
// 返回的 feature 已处理 "s/1xxxx" 与 "share/init?surl=xxx" 两种形态。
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

// ---------- 解析 ----------

// shareSessionOf 解析（或复用缓存的）分享会话。
// 一次成功解析只做：GET 分享页（拿 shareid/uk/bdstoken）→ POST verify（拿访问口令）。
// 相比上游少了一次完整分享页请求，并省掉了进程启动与配置读写的开销。
func (s *Server) shareSessionOf(link, pwd string) (*shareSession, error) {
	l, feature, code, err := normalizeShareLink(link, pwd)
	if err != nil {
		return nil, err
	}
	key := feature + "|" + code
	if sess, ok := s.shares.get(key); ok {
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

	// verify 的响应会 Set-Cookie: BDCLND=<randsk>；同步进内建 cookiejar 后，
	// 后续 /share/list 与 /share/transfer 才被授权。这一步替代上游的第二次分享页拉取。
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
	s.shares.put(sess)
	logInfoKV("分享会话解析完成", map[string]any{"feature": feature, "shareid": sess.shareID})
	return sess, nil
}

// ---------- 列目录 ----------

// shareListDir 列出分享内某一层目录。dir 为空或 "/" 表示分享根目录。
// 返回该层条目与「是否还有下一页」（百度接口按 num 分页，超出需继续请求）。
func (s *Server) shareListDir(sess *shareSession, dir string, page int) ([]baidupcs.ShareEntry, bool, error) {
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
		// 会话可能已失效（提取码重置 / 分享取消），下一次请求重新解析
		if errno == -9 || errno == 2 || errno == 105 {
			s.shares.drop(sess.key)
		}
		return nil, false, fmt.Errorf("%s", msg)
	}
	return entries, len(entries) >= shareListPageSize, nil
}

// ---------- 转存 ----------

// transferSpec 一次转存所需的全部信息（也是任务持久化后重建的依据）
type transferSpec struct {
	Link      string   // 分享链接
	Pwd       string   // 提取码
	Dir       string   // 目标网盘目录
	FsIDs     []int64  // 勾选要转存的 fs_id
	Names     []string // 与 FsIDs 对齐的文件名（生成整合目录名、转存后下载用）
	Collect   bool     // 多选时整合进一个新建子目录
	Download  bool     // 转存成功后接着下载到本地
	ToDirName string   // Collect 时的子目录名（为空则自动生成）
}

// buildTransferURL 构造 /share/transfer 的请求地址（query 携带会话凭据）。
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

// isFloodErrno 判断错误码是否属于「请求过快 / 需要人机验证」这类可退避重试的情况。
// 12 = 需要验证或操作频繁；-6 = 登录态异常；9019/2 = 频控。
// 同名已存在（ErrNo=9）、超出单次上限（ErrNo=4）不在其中，重试也不会成功。
func isFloodErrno(errno int64) bool {
	switch errno {
	case 12, -6, 2, 9019:
		return true
	}
	return false
}

// isSessionStaleErrno 判断错误码是否指向「分享会话已失效」而非限流：
// -9（文件/目录不存在，常见于会话指向的分享已取消）、105（参数/关联非法）、
// 118（签名校验失败）、-33（bdstoken 无效）。命中时丢弃缓存会话以便重建。
func isSessionStaleErrno(errno int64) bool {
	switch errno {
	case -9, 105, 118, -33:
		return true
	}
	return false
}

// transferShare 执行转存。返回服务端给的保存结果描述。
//
// 限流处理：命中可退避错误码时按 8s → 16s → 32s 冷却重试，最多 3 次；
// 期间响应取消信号，不会让「取消任务」变成假按钮。
func (s *Server) transferShare(ctx context.Context, sess *shareSession, spec transferSpec, logf func(string, ...any)) (string, error) {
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
	// 多选 + 整合：先建一个子目录，把选中项都放进该目录，避免污染目标目录
	if spec.Collect && len(spec.FsIDs) > 1 {
		target = path.Join(target, autoCollectName(spec.Names))
	}

	// A5：目录已在本次会话建过就跳过 Mkdir（省一次网络往返）。
	// 用进程内的小集合记录，避免每次转存都盲发一次创建请求。
	ensureRemoteDir(s, pcs, target)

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
		if err := ctx.Err(); err != nil {
			return "", errors.New("已取消")
		}
		resp := pcs.GenerateRequestQuery("POST", params)
		if resp["ErrNo"] == "0" {
			if attempt > 0 {
				logf("第 %d 次重试转存成功", attempt)
			}
			// 用 filenames（上游按 path.Base 逐个取名，可靠）而不是 filename：
			// 上游 filename 走的是 filepath.Split，在 Windows 交叉编译下会把整个
			// 正斜杠路径原样返回，拿它拼下载路径会指到不存在的文件。
			if names := strings.TrimSpace(resp["filenames"]); names != "" {
				return names, nil
			}
			return resp["filename"], nil
		}
		lastMsg = resp["ErrMsg"]
		if lastMsg == "" {
			lastMsg = "转存失败"
		}
		// 同名 / 超上限 / 提取码类错误：重试无意义，直接返回
		errno, _ := strconv.ParseInt(resp["errno"], 10, 64)
		// 会话可能已失效（bdstoken / sign 过期、分享被取消）：丢掉缓存会话，
		// 下一次请求会重新拉分享页重建，避免 10 分钟 TTL 内反复用坏会话重试。
		if isSessionStaleErrno(errno) {
			s.shares.drop(sess.key)
			logf("分享会话可能已失效（errno %d），已丢弃缓存，请重试", errno)
			return "", errors.New(lastMsg)
		}
		if !isFloodErrno(errno) || attempt == floodRetryMax {
			return "", errors.New(lastMsg)
		}
		wait := time.Duration(8<<attempt) * time.Second
		logf("百度限流（errno %d），%d 秒后自动重试（%d/%d）", errno, int(wait.Seconds()), attempt+1, floodRetryMax)
		select {
		case <-ctx.Done():
			return "", errors.New("已取消")
		case <-time.After(wait):
		}
	}
	return "", errors.New(lastMsg)
}

// autoCollectName 生成「多选整合」时的子目录名：优先用第一个文件名，
// 取不到名字时退化为时间戳，保证不污染目标目录且不会重名覆盖。
func autoCollectName(names []string) string {
	if len(names) > 0 {
		if n := strings.TrimSpace(names[0]); n != "" {
			return strings.TrimSuffix(n, path.Ext(n)) + "等文件"
		}
	}
	return "分享转存_" + time.Now().Format("0102-1504")
}

// joinRemotePath 拼网盘路径（统一正斜杠，自动补齐分隔符）
func joinRemotePath(dir, name string) string {
	return path.Join(dir, name)
}

// ensuredDirs 本进程内已确认存在的网盘目录（仅用于跳过重复 Mkdir）
var (
	ensuredDirsMu sync.Mutex
	ensuredDirs   = map[string]time.Time{}
)

// ensureRemoteDir 尽力保证目标目录存在；已建过或建失败都不阻断转存
// （上游同样忽略已存在错误，最终由转存接口自己判断）。
func ensureRemoteDir(s *Server, pcs *baidupcs.BaiduPCS, dir string) {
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
	if s != nil && s.lsCache != nil {
		s.lsCache.invalidate()
	}
}

// ---------- HTTP 接口 ----------

// shareParseResult 分享目录列表响应：前端据此画勾选树
type shareParseResult struct {
	Dir      string                `json:"dir"`      // 当前列出的分享内目录
	Entries  []baidupcs.ShareEntry `json:"entries"`  // 本层条目
	HasMore  bool                  `json:"hasMore"`  // 还有下一页（可继续翻）
	ShortUrl string                `json:"shorturl"` // 分享标识，仅回显便于排查
}

// apiShareParse 解析分享并列出指定层目录（用于前端展示勾选列表）。
func (s *Server) apiShareParse(w http.ResponseWriter, r *http.Request) {
	s.handleShareBrowse(w, r)
}

// apiShareBrowse 同 apiShareParse（语义化命名，供钻取子目录复用）。
func (s *Server) apiShareBrowse(w http.ResponseWriter, r *http.Request) {
	s.handleShareBrowse(w, r)
}

func (s *Server) handleShareBrowse(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Link string `json:"link"`
		Pwd  string `json:"pwd"`
		Dir  string `json:"dir"`
		Page int    `json:"page"`
	}
	if err := decodeBody(r, &req); err != nil {
		fail(w, err)
		return
	}
	link := strings.TrimSpace(req.Link)
	if link == "" {
		fail(w, fmt.Errorf("请输入分享链接"))
		return
	}
	sess, err := s.shareSessionOf(link, strings.TrimSpace(req.Pwd))
	if err != nil {
		fail(w, err)
		return
	}
	dir := cleanRemotePath(strings.TrimSpace(req.Dir))
	entries, hasMore, err := s.shareListDir(sess, dir, req.Page)
	if err != nil {
		fail(w, err)
		return
	}
	if entries == nil {
		entries = []baidupcs.ShareEntry{}
	}
	ok(w, shareParseResult{Dir: dir, Entries: entries, HasMore: hasMore, ShortUrl: sess.feature[1:]})
}
