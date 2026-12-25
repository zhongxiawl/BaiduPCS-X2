package desktop

// 平台无关的小工具。

import (
	"os"
	"path/filepath"
)

// stderrFile 持有重定向后的文件句柄，防止被 GC 回收关闭。
var stderrFile *os.File

func dirOf(p string) string { return filepath.Dir(p) }
