//go:build windows && (386 || arm)

package desktop

import _ "embed"

// loaderBlob 是当前架构对应的 WebView2 加载器（x86）。
// arm(32 位) 同样使用 x86 加载器：这条链路实际很少用，但保证能编出来。
//
//go:embed rt/386/WebView2Loader.dll
var loaderBlob []byte
