package pcsgui

import (
	"github.com/qjfoidnh/BaiduPCS-Go/internal/pcsconfig"
)

// 本文件实现 GUI 侧的配置只读快照（P0-2）。
//
// 背景：上游 pcsconfig.Config 是全局单例，内部只有文件写锁 fileMu，数据字段没有
// 读写锁。GUI 的写接口（登录 / 退出 / 切换 / 改配置）走 opMu 串行化，但读接口
// 若直接遍历 Config.BaiduUserList、读 ActiveUser 字段，与写路径并发时存在理论
// 数据竞争。这里在 Server 内维护一份不可变快照：
//   - 写接口改完上游 Config 后调用 refreshConfig() 重建快照；
//   - 读接口经 snapshot() 取一份快照副本，不再直接触碰上游全局结构；
//   - 快照只拷贝 GUI 需要的展示字段，不带 BDUSS 等敏感凭证。

// accountSnapshot 账号在 GUI 侧的只读快照（不含凭证字段）
type accountSnapshot struct {
	UID     uint64 `json:"uid"`
	Name    string `json:"name"`
	Active  bool   `json:"active"`
	Workdir string `json:"workdir"`
	SaveDir string `json:"saveDir"`
}

// configSnapshot GUI 读取的配置快照；字段与上游 Config 的 GUI 相关项一一对应。
type configSnapshot struct {
	ActiveUID         uint64  // 当前激活账号 UID（0 表示未登录）
	ActiveName        string  // 当前账号昵称
	ActiveSex         string  // 当前账号性别
	ActiveAge         float64 // 当前账号年龄
	ActiveWorkdir     string  // 当前账号工作目录（已规范化）
	ActiveSavePath    string  // 当前账号默认下载根目录
	SaveDir           string  // 全局下载保存目录
	MaxParallel       int     // 下载单文件并发量
	MaxUploadParallel int     // 上传单文件并发量
	MaxDownloadLoad   int     // 同时下载文件数
	MaxUploadLoad     int     // 同时上传文件数
	MaxTransferLoad   int     // 同时转存任务数
	MaxDownloadRate   int64   // 下载限速（字节/秒）
	MaxUploadRate     int64   // 上传限速（字节/秒）
	Proxy             string  // 代理服务器
	ClipWatch         bool    // 是否轮询剪贴板识别分享链接
	GuiTheme          string  // 界面主题 system/light/dark
	GuiAutoRetry      int     // 失败自动重试次数（0 关闭）
	GuiIdleExit       int     // 常驻空闲自动退出阈值（分钟，0 不自动退出）
	IgnoreIllegal     bool    // 是否忽略上传文件名非法字符
	CacheSize         int     // 下载缓存
	UPolicy           string  // 同名文件处理策略
	NoCheck           bool    // 禁用下载 md5 校验
	AppID             int     // 上游 AppID
	Accounts          []accountSnapshot
}

// refreshConfig 从上游全局 Config 重建 GUI 只读快照。
// 调用时机：启动时、以及写接口在 opMu 保护下完成配置变更之后。
func (s *Server) refreshConfig() {
	cfg := pcsconfig.Config
	snap := configSnapshot{
		ActiveUID:         cfg.BaiduActiveUID,
		SaveDir:           cfg.SaveDir,
		MaxParallel:       cfg.MaxParallel,
		MaxUploadParallel: cfg.MaxUploadParallel,
		MaxDownloadLoad:   cfg.MaxDownloadLoad,
		MaxUploadLoad:     cfg.MaxUploadLoad,
		MaxTransferLoad:   cfg.MaxTransferLoad,
		MaxDownloadRate:   cfg.MaxDownloadRate,
		MaxUploadRate:     cfg.MaxUploadRate,
		Proxy:             cfg.Proxy,
		ClipWatch:         cfg.ClipWatch,
		GuiTheme:          cfg.GuiTheme,
		GuiAutoRetry:      cfg.GuiAutoRetry,
		GuiIdleExit:       cfg.GuiIdleExit,
		IgnoreIllegal:     cfg.IgnoreIllegal,
		CacheSize:         cfg.CacheSize,
		UPolicy:           cfg.UPolicy,
		NoCheck:           cfg.NoCheck,
		AppID:             cfg.AppID,
		Accounts:          make([]accountSnapshot, 0, len(cfg.BaiduUserList)),
	}

	if active := cfg.ActiveUser(); active != nil {
		snap.ActiveName = active.Name
		snap.ActiveSex = active.Sex
		snap.ActiveAge = active.Age
		snap.ActiveWorkdir = cleanRemotePath(active.Workdir)
		snap.ActiveSavePath = active.GetSavePath("/")
	}

	for _, u := range cfg.BaiduUserList {
		if u == nil {
			continue
		}
		snap.Accounts = append(snap.Accounts, accountSnapshot{
			UID:     u.UID,
			Name:    u.Name,
			Active:  u.UID == cfg.BaiduActiveUID,
			Workdir: cleanRemotePath(u.Workdir),
			SaveDir: u.GetSavePath("/"),
		})
	}

	s.cfgMu.Lock()
	s.cfgSnap = snap
	s.cfgMu.Unlock()
}

// snapshot 返回当前配置快照的副本（读接口只读本快照，不直接访问上游全局 Config）。
func (s *Server) snapshot() configSnapshot {
	s.cfgMu.RLock()
	defer s.cfgMu.RUnlock()
	return s.cfgSnap
}
