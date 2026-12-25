//go:build windows && amd64

package desktop

import _ "embed"

// loaderBlob 是当前架构对应的 WebView2 加载器（x64）。
// 按架构拆文件而不是「一份代码 + switch」：embed 会把所有列出的文件都打进 exe，
// 四个架构全塞进去等于白胖 400KB，用户在意体积，这里必须分干净。
//
//go:embed rt/amd64/WebView2Loader.dll
var loaderBlob []byte
