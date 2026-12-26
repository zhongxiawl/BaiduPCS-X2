//go:build windows

package desktop

// Windows 本地文件 / 目录选择对话框。
//
// WebView2 出于安全限制，网页里 <input type=file> 只能拿到文件名、拿不到
// 本地绝对路径，所以上传本地文件必须走系统原生对话框。这里沿用旧 GUI 已验证
// 的方案：拉起一个 STA PowerShell 进程调 WinForms 的 OpenFileDialog /
// FolderBrowserDialog，选中的路径经标准输出（UTF-8）回传给 Go。

import (
	"fmt"
	"os/exec"
	"strings"
	"syscall"
)

// runPowerShell 跑一段 STA PowerShell 脚本，隐藏控制台窗口，返回标准输出。
// CREATE_NO_WINDOW（0x08000000）保证对话框弹出过程不出现黑色控制台。
func runPowerShell(script string) (string, error) {
	cmd := exec.Command("powershell.exe", "-NoProfile", "-STA", "-WindowStyle", "Hidden", "-Command", script)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("调用系统对话框失败: %v", err)
	}
	return strings.ReplaceAll(string(out), "\r", ""), nil
}

// pickLocalFiles 弹出系统「打开文件」对话框，返回所选本地绝对路径；用户取消时返回空列表（非错误）。
func pickLocalFiles(title string, multiple bool) ([]string, error) {
	t := strings.ReplaceAll(title, "'", "''")
	multi := "$false"
	if multiple {
		multi = "$true"
	}
	// 脚本内字符串一律单引号，避免与 -Command 参数转义冲突；[char]10 为换行分隔多文件路径。
	script := "[Console]::OutputEncoding=[System.Text.Encoding]::UTF8; " +
		"Add-Type -AssemblyName System.Windows.Forms; " +
		"$owner=New-Object System.Windows.Forms.Form; $owner.TopMost=$true; $owner.ShowInTaskbar=$false; $owner.Opacity=0; $owner.Show(); $owner.Activate(); " +
		"$d=New-Object System.Windows.Forms.OpenFileDialog; " +
		"$d.Title='" + t + "'; $d.Multiselect=" + multi + "; $d.CheckFileExists=$true; $d.RestoreDirectory=$true; " +
		"$r=$d.ShowDialog($owner); $owner.Close(); " +
		"if($r -eq [System.Windows.Forms.DialogResult]::OK){ [Console]::Out.Write(($d.FileNames -join [string][char]10)) }"
	out, err := runPowerShell(script)
	if err != nil {
		return nil, err
	}
	paths := make([]string, 0, 4)
	for _, line := range strings.Split(out, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			paths = append(paths, line)
		}
	}
	return paths, nil
}

// pickLocalFolder 弹出系统「浏览文件夹」对话框，返回所选本地绝对路径；用户取消时返回空串（非错误）。
func pickLocalFolder(title string) (string, error) {
	t := strings.ReplaceAll(title, "'", "''")
	script := "[Console]::OutputEncoding=[System.Text.Encoding]::UTF8; " +
		"Add-Type -AssemblyName System.Windows.Forms; " +
		"$owner=New-Object System.Windows.Forms.Form; $owner.TopMost=$true; $owner.ShowInTaskbar=$false; $owner.Opacity=0; $owner.Show(); $owner.Activate(); " +
		"$d=New-Object System.Windows.Forms.FolderBrowserDialog; " +
		"$d.Description='" + t + "'; $d.ShowNewFolderButton=$true; " +
		"$r=$d.ShowDialog($owner); $owner.Close(); " +
		"if($r -eq [System.Windows.Forms.DialogResult]::OK){ [Console]::Out.Write($d.SelectedPath) }"
	out, err := runPowerShell(script)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(strings.ReplaceAll(out, "\n", "")), nil
}
