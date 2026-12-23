// Package pcsgui 内部日志：写入配置目录下的 gui.log，单文件超限后保留尾部轮转，
// 同时镜像到控制台，便于在隐藏控制台之外留存排障记录。
package pcsgui

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/qjfoidnh/BaiduPCS-Go/internal/pcsconfig"
)

const (
	logMaxBytes = 512 << 10 // 单个日志文件上限 512KB
	logKeepTail = 256 << 10 // 超限时保留尾部 256KB
)

type guiLogger struct {
	mu   sync.Mutex
	path string
	f    *os.File
	w    io.Writer
}

var gLog = &guiLogger{}

// initLogger 打开（或创建）日志文件；失败时降级为丢弃，不影响主流程。
func initLogger() {
	dir := pcsconfig.GetConfigDir()
	_ = os.MkdirAll(dir, 0o700)
	gLog.path = filepath.Join(dir, "gui.log")
	f, err := os.OpenFile(gLog.path, os.O_CREATE|os.O_RDWR|os.O_APPEND, 0o600)
	if err != nil {
		gLog.f = nil
		gLog.w = io.Discard
		return
	}
	gLog.f = f
	gLog.w = f
}

// logPath 返回日志文件绝对路径（供前端「打开日志目录」使用）。
func logPath() string { return gLog.path }

// logf 写一条日志：时间 + 级别 + 内容。
func logf(level, format string, args ...any) {
	line := fmt.Sprintf("%s [%s] %s\n",
		time.Now().Format("2006-01-02 15:04:05"), level, fmt.Sprintf(format, args...))
	gLog.mu.Lock()
	if gLog.f != nil {
		if st, err := gLog.f.Stat(); err == nil && st.Size() > logMaxBytes {
			gLog.rotateLocked()
		}
		if gLog.w != nil {
			_, _ = gLog.w.Write([]byte(line))
		}
	}
	gLog.mu.Unlock()
	// 控制台镜像（开发/命令行启动时可见）
	fmt.Print(line)
}

// rotateLocked 截断日志并保留尾部内容；调用方必须持有 gLog.mu。
func (g *guiLogger) rotateLocked() {
	if g.f == nil {
		return
	}
	// 文件以 O_APPEND 打开，写入后偏移停在末尾；读取保留段前先回到文件头，
	// 否则 ReadAll 从末尾读到空内容，轮转反而把历史日志清空。
	if _, err := g.f.Seek(0, io.SeekStart); err != nil {
		return
	}
	data, _ := io.ReadAll(g.f)
	_ = g.f.Close()
	tail := data
	if len(data) > logKeepTail {
		tail = data[len(data)-logKeepTail:]
	}
	f, err := os.OpenFile(g.path, os.O_CREATE|os.O_RDWR|os.O_TRUNC, 0o600)
	if err != nil {
		g.f = nil
		g.w = io.Discard
		return
	}
	_, _ = f.Write(tail)
	g.f = f
	g.w = f
}

// closeLogger 关闭日志文件，退出程序时调用。
func closeLogger() {
	gLog.mu.Lock()
	defer gLog.mu.Unlock()
	if gLog.f != nil {
		_ = gLog.f.Close()
		gLog.f = nil
		gLog.w = io.Discard
	}
}

// 级别快捷方法
func logInfo(format string, args ...any) { logf("INFO", format, args...) }
func logWarn(format string, args ...any) { logf("WARN", format, args...) }
func logErr(format string, args ...any)  { logf("ERROR", format, args...) }

// logKV 把结构化字段拼成 "key=value" 片段，附加在自由文本消息之后。
// 值含空白、等号或引号时用双引号包裹；便于后续按字段检索 / 接入采集器。
func logKV(fields map[string]any) string {
	if len(fields) == 0 {
		return ""
	}
	keys := make([]string, 0, len(fields))
	for k := range fields {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		v := fmt.Sprintf("%v", fields[k])
		if strings.ContainsAny(v, " =\"") {
			v = strconv.Quote(v)
		}
		parts = append(parts, k+"="+v)
	}
	return " " + strings.Join(parts, " ")
}

// logInfoKV / logWarnKV / logErrKV 带结构化字段的级别快捷方法。
func logInfoKV(msg string, fields map[string]any) { logf("INFO", "%s%s", msg, logKV(fields)) }
func logWarnKV(msg string, fields map[string]any) { logf("WARN", "%s%s", msg, logKV(fields)) }
func logErrKV(msg string, fields map[string]any)  { logf("ERROR", "%s%s", msg, logKV(fields)) }
