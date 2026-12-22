package main

import (
	"os"
	"path/filepath"
	"testing"
	"unicode/utf8"
)

// 随机模板和应用元数据不能产生 panic、非法 UTF-8、路径分隔符或超限文件名。
func FuzzRenderBase(f *testing.F) {
	f.Add("{name}_v{version}", "应用", "1.0", "original")
	f.Add("{version}_{name}_signed", "工具_v", "", "a/b")
	f.Add("{name} ({version})", "中文\x00\nName", "1/2", "原文件")
	f.Fuzz(func(t *testing.T, tpl, name, version, original string) {
		base := renderBase(tpl, Meta{Name: name, Version: version, Code: version, Package: "pkg"}, original, ".apk")
		if base == "" || !utf8.ValidString(base) {
			t.Fatalf("生成了空名或非法 UTF-8：%q", base)
		}
		if utf8.RuneCountInString(base) > maxBaseRunes || len(base)+len(".apk") > maxNameBytes {
			t.Fatalf("文件名超限：%q", base)
		}
		if illegalChars.MatchString(base) || base == "." || base == ".." {
			t.Fatalf("生成了非法文件名：%q", base)
		}
	})
}

// 任意畸形 ZIP 都必须返回正常错误，不能 panic 或挂死。
func FuzzParseModuleZip(f *testing.F) {
	f.Add([]byte("not a zip"))
	f.Add([]byte("PK\x03\x04broken"))
	f.Add([]byte{})
	f.Fuzz(func(t *testing.T, data []byte) {
		p := filepath.Join(t.TempDir(), "input.zip")
		if err := os.WriteFile(p, data, 0o600); err != nil {
			t.Fatal(err)
		}
		_, _ = parseModuleZip(p)
	})
}
