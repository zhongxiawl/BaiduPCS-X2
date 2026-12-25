package desktop

// Options 桌面内核启动参数。定义在平台无关文件里，
// 因为非 Windows 平台的桩实现也要用同一个签名（保证 main 侧调用无需分平台）。

// Options 启动参数
type Options struct {
	Version   string // 版本号，显示在标题栏与前端
	UserData  string // WebView2 用户数据目录（放配置目录下，便于整体清理）
	ConfigDir string // 配置目录，日志与运行时文件都放这里
}
