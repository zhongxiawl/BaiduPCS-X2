@echo off
chcp 65001 >nul
setlocal
cd /d "%~dp0"

rem ===== BaiduPCS-Go 桌面版（GUI）一键编译脚本 =====
rem 用法：把本脚本放在 BaiduPCS-Go 源码根目录（与 go.mod 同级），双击运行。
rem 需要：Go 1.23 或更高版本（https://go.dev/dl/），首次编译会联网下载依赖模块。
rem 国内网络较慢时，可先在命令行执行：set GOPROXY=https://goproxy.cn,direct

if not exist go.mod (
  echo [错误] 当前目录没有 go.mod，请把本脚本放到 BaiduPCS-Go 源码根目录再运行。
  pause
  exit /b 1
)
where go >nul 2>nul
if errorlevel 1 (
  echo [错误] 未找到 go 命令，请先安装 Go 1.23+ 并把它加入 PATH。
  pause
  exit /b 1
)

set CGO_ENABLED=0
set GOOS=windows
set GOARCH=amd64
if not exist dist mkdir dist
echo 正在校验 go vet 与单元测试 ...
go vet ./internal/pcsgui/ ./internal/pcsconfig/
if errorlevel 1 (
  echo.
  echo [失败] go vet 校验未通过。
  pause
  exit /b 1
)
go test -count=1 ./internal/pcsgui/ ./internal/pcsconfig/
if errorlevel 1 (
  echo.
  echo [失败] 单元测试未通过。
  pause
  exit /b 1
)
rem 竞态检测需 CGO/gcc，开发机可手动执行：go test -race -count=1 ./internal/pcsgui/ ./internal/pcsconfig/

echo 正在编译 dist\BaiduPCS-X2.exe ...
go build -trimpath -ldflags "-s -w -X main.Version=v4.4.3-gui-by中夏" -o "dist\BaiduPCS-X2.exe" .
if errorlevel 1 (
  echo.
  echo [失败] 编译出错，请查看上面的 Go 输出信息。
  pause
  exit /b 1
)
echo.
echo [完成] 已生成 dist\BaiduPCS-X2.exe
pause
