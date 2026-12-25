#!/bin/sh
# BaiduPCS-X2（二代）编译脚本
# 用法：把本脚本放在源码根目录（与 go.mod 同级），执行  sh build-gui.sh
# 作用：交叉编译出 Windows x64 的 dist/BaiduPCS-X2.exe（在 Windows 的 Git Bash 里也可用）。
# 需要：Go 1.23 或更高版本；国内网络可先执行 export GOPROXY=https://goproxy.cn,direct
set -e
cd "$(dirname "$0")"
[ -f go.mod ] || { echo "[错误] 当前目录没有 go.mod，请把脚本放到源码根目录再运行"; exit 1; }
mkdir -p dist

echo "正在校验 go vet 与单元测试 ..."
go vet ./internal/pcsgui/ ./internal/pcsconfig/
go test -count=1 ./internal/pcsgui/ ./internal/pcsconfig/
# 竞态检测需 CGO/gcc，可在开发机手动执行：go test -race -count=1 ./internal/pcsgui/ ./internal/pcsconfig/

CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -trimpath -ldflags "-s -w -X main.Version=v4.5.0-gui-by中夏" -o "dist/BaiduPCS-X2.exe" .
echo "[完成] 已生成 dist/BaiduPCS-X2.exe"
