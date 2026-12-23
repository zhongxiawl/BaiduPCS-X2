package pcsconfig

import "testing"

func TestNormalizeTheme(t *testing.T) {
	cases := []struct {
		in, want string
	}{
		{"", "system"},
		{"system", "system"},
		{"light", "light"},
		{"dark", "dark"},
		{"pink", "system"},
	}
	for _, tc := range cases {
		c := NewConfig("")
		c.GuiTheme = tc.in
		c.normalizeTheme()
		if c.GuiTheme != tc.want {
			t.Errorf("normalizeTheme(%q) = %q, want %q", tc.in, c.GuiTheme, tc.want)
		}
	}
}

func TestMigrateSaveDir(t *testing.T) {
	cases := []struct {
		name     string
		saveDir  string
		preserve bool
	}{
		{"空目录迁移到系统下载目录", "", false},
		{"本桌面版早期默认值迁移", `D:\BaiduPCS下载`, false},
		{"上游解压包默认 Downloads 迁移", `D:\BaiduPCS-Go-v4.0.2-windows-x64\Downloads`, false},
		{"自定义目录保留", `E:\自定义\下载目录`, true},
		{"Downloads 下的自定义子目录保留", `D:\BaiduPCS-Go\Downloads\game`, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := NewConfig("")
			c.SaveDir = tc.saveDir
			c.migrateSaveDir()
			if tc.preserve {
				if c.SaveDir != tc.saveDir {
					t.Errorf("自定义目录被改写: %q", c.SaveDir)
				}
				return
			}
			if c.SaveDir == "" || c.SaveDir == tc.saveDir {
				t.Errorf("遗留目录未迁移: %q", c.SaveDir)
			}
		})
	}
}
