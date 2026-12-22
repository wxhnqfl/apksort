package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// 排除规则：只匹配文件名，不区分大小写，支持通配。
func TestExcludedName(t *testing.T) {
	pats := []string{"*.part", "广告*.jpg", "*.TMP"}
	cases := map[string]bool{
		"下载中.apk.part": true,
		"广告图.jpg":      true,
		"广告图.JPG":      true,
		"临时.TMP":       true,
		"正常.apk":       false,
		"图片.png":       false,
	}
	for name, want := range cases {
		if got := excludedName(name, pats); got != want {
			t.Errorf("%s 排除判断为 %v，期望 %v", name, got, want)
		}
	}
	if excludedName("任意.apk", nil) {
		t.Error("空规则不应排除任何文件")
	}
	// 非法通配不应 panic，也不匹配
	if excludedName("x.apk", []string{"[abc"}) {
		t.Error("非法通配不应命中")
	}
}

// 日期子文件夹：不分 / 按年 / 按年月。
func TestCategoryDestDateFolders(t *testing.T) {
	mod := time.Date(2026, 12, 22, 10, 0, 0, 0, time.Local)
	base := "/sdcard/Download/图片"
	if got := categoryDest(CategoryConfig{Dest: base}, mod); got != base {
		t.Errorf("不分时目标为 %s", got)
	}
	if got := categoryDest(CategoryConfig{Dest: base, DateFolders: "year"}, mod); got != filepath.Join(base, "2026") {
		t.Errorf("按年目标为 %s", got)
	}
	if got := categoryDest(CategoryConfig{Dest: base, DateFolders: "month"}, mod); got != filepath.Join(base, "2026-12") {
		t.Errorf("按年月目标为 %s", got)
	}
}

// 排除规则在整理时生效：命中文件保持不动，也不进候选。
func TestProcessExcludes(t *testing.T) {
	root := t.TempDir()
	src := filepath.Join(root, "Download")
	state := filepath.Join(root, "state")
	if err := os.MkdirAll(state, 0o700); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(src, "正常.pdf"), "pdf")
	writeTestFile(t, filepath.Join(src, "跳过.tmp"), "tmp")
	writeTestFile(t, filepath.Join(src, "广告1.jpg"), "jpg")

	cfg := defaultConfig("/sdcard")
	cfg.Source = src
	cfg.ApkEnabled = false
	cfg.ModuleEnabled = false
	cfg.Excludes = []string{"*.tmp", "广告*.jpg"}
	for i := range cfg.Categories {
		if cfg.Categories[i].ID == "doc" {
			cfg.Categories[i].Enabled = true
			cfg.Categories[i].Dest = filepath.Join(src, "文档")
		}
		if cfg.Categories[i].ID == "image" {
			cfg.Categories[i].Enabled = true
			cfg.Categories[i].Dest = filepath.Join(src, "图片")
		}
	}
	paths := Paths{State: state, Storage: root}
	items, sum, err := process(paths, cfg, false, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	if sum.Candidates != 1 || sum.Moved != 1 {
		t.Fatalf("只应处理 1 个：%+v", sum)
	}
	if !fileExists(filepath.Join(src, "文档", "正常.pdf")) {
		t.Error("正常文件没有整理")
	}
	for _, name := range []string{"跳过.tmp", "广告1.jpg"} {
		if !fileExists(filepath.Join(src, name)) {
			t.Errorf("被排除的文件被移动了：%s", name)
		}
	}
	for _, it := range items {
		if strings.Contains(it.FileName, "tmp") || strings.HasPrefix(it.FileName, "广告") {
			t.Errorf("被排除文件进入结果：%s", it.FileName)
		}
	}
}

// 分类开启日期子文件夹后，实际落盘路径带年/年月目录。
func TestProcessDateFolders(t *testing.T) {
	root := t.TempDir()
	src := filepath.Join(root, "Download")
	state := filepath.Join(root, "state")
	if err := os.MkdirAll(state, 0o700); err != nil {
		t.Fatal(err)
	}
	img := filepath.Join(src, "照片.png")
	writeTestFile(t, img, "png")
	mod := time.Date(2026, 12, 22, 10, 0, 0, 0, time.Local)
	if err := os.Chtimes(img, mod, mod); err != nil {
		t.Fatal(err)
	}

	cfg := defaultConfig("/sdcard")
	cfg.Source = src
	cfg.ApkEnabled = false
	cfg.ModuleEnabled = false
	for i := range cfg.Categories {
		if cfg.Categories[i].ID == "image" {
			cfg.Categories[i].Enabled = true
			cfg.Categories[i].Dest = filepath.Join(src, "图片")
			cfg.Categories[i].DateFolders = "month"
		}
	}
	paths := Paths{State: state, Storage: root}
	items, sum, err := process(paths, cfg, false, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	if sum.Moved != 1 {
		t.Fatalf("图片没有整理：%+v", sum)
	}
	want := filepath.Join(src, "图片", "2026-12", "照片.png")
	if !fileExists(want) {
		t.Fatalf("没有落到年月目录：%s（结果 %s）", want, items[0].Dest)
	}
	if items[0].DestDir != filepath.Join(src, "图片", "2026-12") {
		t.Errorf("结果里的目标目录不对：%s", items[0].DestDir)
	}
}

// 排除规则与日期选项的配置校验。
func TestValidateExcludesAndDateFolders(t *testing.T) {
	root := t.TempDir()
	base := defaultConfig("/sdcard")
	base.Source = filepath.Join(root, "Download")
	base.ApkDest = filepath.Join(root, "APK")
	base.ModuleDest = filepath.Join(root, "模块")
	if err := os.MkdirAll(base.Source, 0o755); err != nil {
		t.Fatal(err)
	}

	good := base
	good.Excludes = []string{"*.tmp", " *.part ", "*.TMP", ""}
	if err := validateConfig(&good, "/sdcard"); err != nil {
		t.Fatalf("合法排除规则被拒：%v", err)
	}
	if len(good.Excludes) != 2 || good.Excludes[0] != "*.tmp" || good.Excludes[1] != "*.part" {
		t.Errorf("排除规则没有去重/去空：%v", good.Excludes)
	}

	for name, list := range map[string][]string{
		"含路径":  {"a/b"},
		"含两点":  {".."},
		"非法通配": {"[abc"},
		"过长":   {strings.Repeat("文", 65)},
	} {
		cfg := base
		cfg.Excludes = list
		if err := validateConfig(&cfg, "/sdcard"); err == nil {
			t.Errorf("%s 的排除规则应被拒绝", name)
		}
	}
	many := make([]string, 0, 101)
	for i := 0; i < 101; i++ {
		many = append(many, "f"+strings.Repeat("x", i%10)+string(rune('a'+i%26))+strings.Repeat("z", i/26)+".tmp")
	}
	cfg := base
	cfg.Excludes = many
	if err := validateConfig(&cfg, "/sdcard"); err == nil {
		t.Error("超过 100 条排除规则应被拒绝")
	}

	for _, bad := range []string{"day", "YEAR"} {
		cfg := base
		cfg.Categories = append([]CategoryConfig{}, base.Categories...)
		cfg.Categories[0].DateFolders = bad
		if err := validateConfig(&cfg, "/sdcard"); err == nil {
			t.Errorf("非法日期选项 %q 应被拒绝", bad)
		}
	}
}

// v1.6（schema 2）配置升级到 v1.7：补空排除、通知关闭、日期子文件夹不分。
func TestConfigMigrationFromV2(t *testing.T) {
	root := t.TempDir()
	state := filepath.Join(root, "state")
	if err := os.MkdirAll(state, 0o700); err != nil {
		t.Fatal(err)
	}
	old := Config{
		Schema: 2, AutoSort: false, IntervalSeconds: 9, SettleSeconds: 1,
		Source: "/sdcard/Download", ApkEnabled: true, ApkDest: "/sdcard/Download/APK",
		ApkTemplate: "{name}", ModuleEnabled: false, Dedupe: true, Conflict: conflictSkip,
		Categories: []CategoryConfig{{ID: "image", Enabled: true, Dest: "/sdcard/Download/图片", Template: "{original}"}},
	}
	data, err := json.Marshal(old)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(configPath(state), data, 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := loadConfig(state, "/sdcard")
	if err != nil {
		t.Fatalf("v2 配置读取失败：%v", err)
	}
	if cfg.Schema != configSchema || cfg.IntervalSeconds != 9 || cfg.SettleSeconds != 1 || cfg.Conflict != conflictSkip || !cfg.Dedupe {
		t.Errorf("迁移丢设置：%+v", cfg)
	}
	if cfg.Excludes == nil || len(cfg.Excludes) != 0 || cfg.Notify {
		t.Errorf("排除/通知默认值不对：%v %v", cfg.Excludes, cfg.Notify)
	}
	if len(cfg.Categories) != len(categoryDefs) {
		t.Fatalf("分类没有补齐：%d", len(cfg.Categories))
	}
	for _, c := range cfg.Categories {
		if c.DateFolders != "" {
			t.Errorf("分类 %s 日期子文件夹默认应为空：%q", c.ID, c.DateFolders)
		}
	}
	// 保存后再读，仍然是 schema 3
	if err := saveConfig(state, cfg); err != nil {
		t.Fatal(err)
	}
	again, err := loadConfig(state, "/sdcard")
	if err != nil || again.Schema != configSchema {
		t.Fatalf("保存后读取失败：%v %+v", err, again)
	}
}

// 通知文案：覆盖、去重、跳过、失败都有说明。
func TestNotifyText(t *testing.T) {
	if got := notifyText(Summary{}); got != "本次没有需要整理的文件" {
		t.Errorf("空结果文案：%s", got)
	}
	got := notifyText(Summary{Moved: 3, Overwritten: 1, Deduped: 2, Skipped: 1, Failed: 1})
	for _, want := range []string{"已整理 3 个文件", "覆盖 1", "去重 2", "跳过 1", "失败 1 个"} {
		if !strings.Contains(got, want) {
			t.Errorf("通知文案缺少 %q：%s", want, got)
		}
	}
	// 未开启通知时不执行任何命令（这里只验证判断分支，不依赖设备是否有 cmd）
	notifyResult(Config{Notify: false}, Summary{Moved: 5})
}

// 未来版本（schema 4）的配置必须明确报错，不能被迁移逻辑悄悄降级。
func TestLoadConfigRejectsFutureSchema(t *testing.T) {
	root := t.TempDir()
	state := filepath.Join(root, "state")
	if err := os.MkdirAll(state, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(configPath(state), []byte(`{"schema":4}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadConfig(state, "/sdcard"); err == nil || !strings.Contains(err.Error(), "不支持的配置版本") {
		t.Fatalf("未来版本配置应报错，实际：%v", err)
	}
}
