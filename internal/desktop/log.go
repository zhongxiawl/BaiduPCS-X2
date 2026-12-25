package desktop

// 桌面版日志：写文件 + stderr。GUI 程序没有控制台，用户看不到 stdout，
// 所以任何启动期错误都必须落到文件里，并在界面上提供「看日志」入口。

import (
	"io"
	"log"
	"os"
	"path/filepath"
)

// initDesktopLogger 打开日志文件（追加写）。路径不可用时退回只写 stderr。
func initDesktopLogger(p string) {
	log.SetFlags(log.LstdFlags | log.Lmicroseconds)
	if p == "" {
		return
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return
	}
	f, err := os.OpenFile(p, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return
	}
	// 如果 stderr 已经被重定向到同一个日志文件（双击启动的路径就是如此），
	// 就不能再 MultiWriter，否则每行会写两遍。
	if stderrFile != nil {
		log.SetOutput(f)
	} else {
		log.SetOutput(io.MultiWriter(f, os.Stderr))
	}
}

func logInfo(format string, args ...any) { log.Printf("[INFO] "+format, args...) }
func logWarn(format string, args ...any) { log.Printf("[WARN] "+format, args...) }
func logErr(format string, args ...any)  { log.Printf("[ERR ] "+format, args...) }
