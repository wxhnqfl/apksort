package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func writeTestFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func readTestFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("读取 %s 失败：%v", path, err)
	}
	return string(b)
}

// 覆盖模式：旧文件被新文件替换，大小与内容都变成新的，源文件消失。
func TestConflictOverwrite(t *testing.T) {
	root := t.TempDir()
	src := filepath.Join(root, "src", "新.pdf")
	dest := filepath.Join(root, "dest")
	writeTestFile(t, src, "new-content")
	writeTestFile(t, filepath.Join(dest, "新.pdf"), "old-and-longer-content")

	dst, action, oldSize, err := placeFile(src, dest, "新", ".pdf", false, conflictOverwrite)
	if err != nil || action != "overwritten" {
		t.Fatalf("覆盖失败：action=%q err=%v", action, err)
	}
	if oldSize != int64(len("old-and-longer-content")) {
		t.Errorf("旧文件大小记录错误：%d", oldSize)
	}
	if got := readTestFile(t, dst); got != "new-content" {
		t.Errorf("目标内容应为新文件：%q", got)
	}
	if fileExists(src) {
		t.Error("覆盖后源文件应已删除")
	}
}

// 跳过模式：同名不同内容时不动源文件，目标保持旧内容。
func TestConflictSkip(t *testing.T) {
	root := t.TempDir()
	src := filepath.Join(root, "src", "报告.docx")
	dest := filepath.Join(root, "dest")
	writeTestFile(t, src, "new")
	writeTestFile(t, filepath.Join(dest, "报告.docx"), "old")

	dst, action, _, err := placeFile(src, dest, "报告", ".docx", false, conflictSkip)
	if err != nil || action != "skipped" {
		t.Fatalf("跳过失效：action=%q err=%v", action, err)
	}
	if dst != filepath.Join(dest, "报告.docx") {
		t.Errorf("跳过时目标路径不对：%s", dst)
	}
	if !fileExists(src) {
		t.Error("跳过模式不能移动源文件")
	}
	if got := readTestFile(t, filepath.Join(dest, "报告.docx")); got != "old" {
		t.Errorf("跳过模式不能改目标文件：%q", got)
	}
}

// 去重优先于覆盖/跳过：内容完全相同时删除新下载的重复文件。
func TestConflictDedupePrecedesPolicy(t *testing.T) {
	for _, policy := range []string{conflictSkip, conflictOverwrite, conflictRename} {
		root := t.TempDir()
		src := filepath.Join(root, "src", "同.mp3")
		dest := filepath.Join(root, "dest")
		writeTestFile(t, src, "same-body")
		writeTestFile(t, filepath.Join(dest, "同.mp3"), "same-body")
		_, action, _, err := placeFile(src, dest, "同", ".mp3", true, policy)
		if err != nil || action != "dedupe" {
			t.Fatalf("%s 去重失效：action=%q err=%v", policy, action, err)
		}
		if fileExists(src) {
			t.Errorf("%s 去重后源文件应删除", policy)
		}
	}
}

// 覆盖模式遇到同名文件夹时必须报错，不能删除文件夹。
func TestConflictOverwriteDir(t *testing.T) {
	root := t.TempDir()
	src := filepath.Join(root, "src", "x.pdf")
	dest := filepath.Join(root, "dest")
	writeTestFile(t, src, "a")
	if err := os.MkdirAll(filepath.Join(dest, "x.pdf"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := placeFile(src, dest, "x", ".pdf", false, conflictOverwrite); err == nil {
		t.Fatal("目标是同名文件夹时应报错")
	}
	if !fileExists(src) {
		t.Error("报错时源文件必须保留")
	}
	if fi, err := os.Stat(filepath.Join(dest, "x.pdf")); err != nil || !fi.IsDir() {
		t.Error("报错时目标文件夹必须保留")
	}
}

// 跨文件系统的覆盖：先在目标目录写临时文件再原子替换。
func TestConflictOverwriteCrossDevice(t *testing.T) {
	shm, err := os.MkdirTemp("/dev/shm", "apksort-xdev-")
	if err != nil {
		t.Skip("没有 /dev/shm，跳过跨文件系统覆盖测试")
	}
	defer os.RemoveAll(shm)
	root := t.TempDir()
	devOf := func(p string) uint64 {
		fi, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		return fi.Sys().(*syscall.Stat_t).Dev
	}
	if devOf(root) == devOf(shm) {
		t.Skip("目标与源在同一文件系统，跳过")
	}
	src := filepath.Join(shm, "跨盘.jpeg")
	dest := filepath.Join(root, "dest")
	writeTestFile(t, src, "brand-new")
	writeTestFile(t, filepath.Join(dest, "跨盘.jpeg"), "old")
	old := time.Now().Add(-3 * time.Hour).Truncate(time.Second)
	if err := os.Chtimes(src, old, old); err != nil {
		t.Fatal(err)
	}

	dst, action, _, err := placeFile(src, dest, "跨盘", ".jpeg", false, conflictOverwrite)
	if err != nil || action != "overwritten" {
		t.Fatalf("跨盘覆盖失败：action=%q err=%v", action, err)
	}
	if got := readTestFile(t, dst); got != "brand-new" {
		t.Errorf("跨盘覆盖内容错误：%q", got)
	}
	if fileExists(src) {
		t.Error("跨盘覆盖后源文件应删除")
	}
	if fi, err := os.Stat(dst); err != nil || !fi.ModTime().Truncate(time.Second).Equal(old) {
		t.Errorf("跨盘覆盖应保留新文件修改时间：%v", fi.ModTime())
	}
	// 临时文件不能留在目标目录。
	entries, err := os.ReadDir(dest)
	if err != nil || len(entries) != 1 {
		t.Fatalf("目标目录应只剩一个文件：%v %v", entries, err)
	}
}

// 预览阶段按策略给出覆盖/跳过/编号，且不改动文件。
func TestPreviewConflictPolicies(t *testing.T) {
	root := t.TempDir()
	dest := filepath.Join(root, "dest")
	src := filepath.Join(root, "src", "a.pdf")
	writeTestFile(t, src, "new")
	writeTestFile(t, filepath.Join(dest, "a.pdf"), "older")

	dst, st, oldSize, err := previewDest(dest, "a", ".pdf", src, false, conflictOverwrite, nil)
	if err != nil || st != "overwrite" || oldSize != int64(len("older")) || dst != filepath.Join(dest, "a.pdf") {
		t.Fatalf("覆盖预览错误：%s %s %d %v", dst, st, oldSize, err)
	}
	_, st, _, err = previewDest(dest, "a", ".pdf", src, false, conflictSkip, nil)
	if err != nil || st != "skip" {
		t.Fatalf("跳过预览错误：%s %v", st, err)
	}
	d2, st, _, err := previewDest(dest, "a", ".pdf", src, false, conflictRename, nil)
	if err != nil || st != "move" || filepath.Base(d2) != "a (2).pdf" {
		t.Fatalf("编号预览错误：%s %s %v", d2, st, err)
	}
	if got := readTestFile(t, filepath.Join(dest, "a.pdf")); got != "older" {
		t.Error("预览不能改动目标文件")
	}
}

func TestRenderGeneric(t *testing.T) {
	mod := time.Date(2026, 12, 22, 10, 0, 0, 0, time.Local)
	cases := []struct{ tpl, original, ext, want string }{
		{"{original}", "原文件名", ".jpg", "原文件名"},
		{"{name}", "图 片", ".jpg", "图 片"},
		{"{date}_{name}", "截图", ".png", "2026-12-22_截图"},
		{"{name}.{ext}", "手册", ".pdf", "手册.pdf"},
		{"", "空模板", ".txt", "空模板"},
		{"  ", "空模板", ".txt", "空模板"},
		{"{name}/非法:字符", "a", ".txt", "a_非法_字符"},
	}
	for _, c := range cases {
		if got := renderGeneric(c.tpl, c.original, c.ext, mod); got != c.want {
			t.Errorf("renderGeneric(%q)=%q，期望 %q", c.tpl, got, c.want)
		}
	}
	long := strings.Repeat("中", 200)
	if got := renderGeneric("{name}", long, ".txt", mod); len(got) > maxNameBytes-len(".txt") || len([]rune(got)) > maxBaseRunes {
		t.Errorf("超长名字未被截断：%d 字节", len(got))
	}
}

func TestCategoryForExt(t *testing.T) {
	cases := map[string]string{".jpg": "image", ".HEIC": "image", ".pdf": "doc", ".mp3": "audio", ".mp4": "video", ".rar": "archive", ".apk": "", ".zip": "", ".unknownext": ""}
	for ext, want := range cases {
		got := ""
		if def, ok := categoryForExt(strings.ToLower(ext)); ok {
			got = def.ID
		}
		if got != want {
			t.Errorf("%s 分类为 %q，期望 %q", ext, got, want)
		}
	}
}

// 分类整理：只动启用的分类，未启用的和未知类型保持原位。
func TestProcessCategories(t *testing.T) {
	root := t.TempDir()
	src := filepath.Join(root, "Download")
	state := filepath.Join(root, "state")
	if err := os.MkdirAll(state, 0o700); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(src, "风景.jpg"), "jpg")
	writeTestFile(t, filepath.Join(src, "合同.pdf"), "pdf")
	writeTestFile(t, filepath.Join(src, "歌.mp3"), "mp3")
	writeTestFile(t, filepath.Join(src, "未知.bin"), "bin")

	cfg := defaultConfig("/sdcard")
	cfg.Source = src
	cfg.ApkEnabled = false
	cfg.ModuleEnabled = false
	for i := range cfg.Categories {
		switch cfg.Categories[i].ID {
		case "image":
			cfg.Categories[i].Enabled = true
			cfg.Categories[i].Dest = filepath.Join(src, "图片")
		case "doc":
			cfg.Categories[i].Enabled = true
			cfg.Categories[i].Dest = filepath.Join(src, "文档")
			cfg.Categories[i].Template = "{date}_{name}"
		}
	}
	paths := Paths{State: state, Storage: root}

	items, sum, err := process(paths, cfg, true, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	if sum.Candidates != 2 || sum.Moved != 2 {
		t.Fatalf("预览统计错误：%+v", sum)
	}
	if fileExists(filepath.Join(src, "图片", "风景.jpg")) {
		t.Fatal("预览不能真的移动文件")
	}
	for _, it := range items {
		if it.Status != "plan" {
			t.Errorf("预览状态应为 plan：%+v", it)
		}
	}

	items, sum, err = process(paths, cfg, false, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	if sum.Moved != 2 || sum.Failed != 0 {
		t.Fatalf("整理统计错误：%+v", sum)
	}
	if !fileExists(filepath.Join(src, "图片", "风景.jpg")) {
		t.Error("图片没有移动")
	}
	docs, err := os.ReadDir(filepath.Join(src, "文档"))
	if err != nil || len(docs) != 1 || !strings.HasSuffix(docs[0].Name(), "_合同.pdf") {
		t.Fatalf("文档命名或移动错误：%v %v", docs, err)
	}
	if !fileExists(filepath.Join(src, "歌.mp3")) {
		t.Error("未启用的音频分类不应移动文件")
	}
	if !fileExists(filepath.Join(src, "未知.bin")) {
		t.Error("未启用的其他分类不应移动文件")
	}
	types := map[string]bool{}
	for _, it := range items {
		types[it.Type] = true
	}
	if !types["image"] || !types["doc"] {
		t.Errorf("条目类型错误：%+v", items)
	}

	// 打开“其他文件”后，未知类型也要归到该目录。
	for i := range cfg.Categories {
		if cfg.Categories[i].ID == "other" {
			cfg.Categories[i].Enabled = true
			cfg.Categories[i].Dest = filepath.Join(src, "其他")
		}
	}
	if _, sum, err = process(paths, cfg, false, false, nil); err != nil || sum.Moved != 1 {
		t.Fatalf("其他分类整理失败：%+v %v", sum, err)
	}
	if !fileExists(filepath.Join(src, "其他", "未知.bin")) {
		t.Error("其他分类没有收走未知类型文件")
	}
	if !fileExists(filepath.Join(src, "歌.mp3")) {
		t.Error("明确关闭的音频分类不应被“其他”收走")
	}
}

// 普通 zip 在压缩包分类开启时整理，模块 zip 不会被当成普通压缩包。
func TestProcessArchiveSkipsModuleZip(t *testing.T) {
	root := t.TempDir()
	src := filepath.Join(root, "Download")
	state := filepath.Join(root, "state")
	if err := os.MkdirAll(state, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(src, 0o755); err != nil {
		t.Fatal(err)
	}
	writeZip(t, filepath.Join(src, "资料.zip"), map[string]string{"说明.txt": "普通压缩包，没有 module.prop"})
	writeZip(t, filepath.Join(src, "模块包.zip"), map[string]string{
		"module.prop": "id=demo\nname=演示模块\nversion=1.0\nversionCode=1\n",
	})

	cfg := defaultConfig("/sdcard")
	cfg.Source = src
	cfg.ApkEnabled = false
	cfg.ModuleEnabled = false // 模块整理关闭，模块 zip 应保持不动
	for i := range cfg.Categories {
		if cfg.Categories[i].ID == "archive" {
			cfg.Categories[i].Enabled = true
			cfg.Categories[i].Dest = filepath.Join(src, "压缩包")
		}
	}
	paths := Paths{State: state, Storage: root}
	_, sum, err := process(paths, cfg, false, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	if sum.Moved != 1 {
		t.Fatalf("只应移动普通 zip：%+v", sum)
	}
	if !fileExists(filepath.Join(src, "压缩包", "资料.zip")) {
		t.Error("普通 zip 没有移动到压缩包目录")
	}
	if !fileExists(filepath.Join(src, "模块包.zip")) {
		t.Error("模块整理关闭时模块 zip 不能被当成压缩包搬走")
	}
}

// 旧版（schema 1）配置升级：保留用户设置，补上同名策略与关闭的分类。
func TestConfigMigrationFromV1(t *testing.T) {
	dir := t.TempDir()
	old := `{"schema":1,"autoSort":false,"intervalSeconds":42,"settleSeconds":9,"source":"/sdcard/Download","apkEnabled":true,"apkDest":"/sdcard/我的APK","apkTemplate":"{pkg}_{version}","moduleEnabled":false,"moduleDest":"/sdcard/模块","moduleTemplate":"{name}_{version}","dedupe":true}`
	if err := os.WriteFile(configPath(dir), []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := loadConfig(dir, "/sdcard")
	if err != nil {
		t.Fatalf("旧配置升级失败：%v", err)
	}
	if cfg.Schema != configSchema || cfg.Conflict != conflictRename {
		t.Errorf("升级后缺少默认值：schema=%d conflict=%q", cfg.Schema, cfg.Conflict)
	}
	if cfg.IntervalSeconds != 42 || cfg.ApkDest != "/sdcard/我的APK" || cfg.ApkTemplate != "{pkg}_{version}" || !cfg.Dedupe || cfg.ModuleEnabled {
		t.Errorf("旧设置没有保留：%+v", cfg)
	}
	if len(cfg.Categories) != len(categoryDefs) {
		t.Fatalf("分类数量错误：%d", len(cfg.Categories))
	}
	for _, c := range cfg.Categories {
		if c.Enabled || c.Dest == "" || c.Template == "" {
			t.Errorf("升级后的分类应为关闭且有默认值：%+v", c)
		}
	}
	// 保存后再读，设置保持一致。
	if err := saveConfig(dir, cfg); err != nil {
		t.Fatal(err)
	}
	again, err := loadConfig(dir, "/sdcard")
	if err != nil {
		t.Fatal(err)
	}
	if again.Conflict != conflictRename || len(again.Categories) != len(categoryDefs) {
		t.Errorf("保存后再次读取不一致：%+v", again)
	}
	var raw map[string]any
	data, _ := os.ReadFile(configPath(dir))
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatal(err)
	}
	if raw["schema"].(float64) != float64(configSchema) {
		t.Errorf("保存的 schema 未升级：%v", raw["schema"])
	}
}
