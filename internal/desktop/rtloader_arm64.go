//go:build windows && arm64

package desktop

import _ "embed"

// loaderBlob 是当前架构对应的 WebView2 加载器（arm64）。
//
//go:embed rt/arm64/WebView2Loader.dll
var loaderBlob []byte
