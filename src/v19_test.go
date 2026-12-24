package main

import (
	"math"
	"os"
	"path/filepath"
	"testing"
)

func v19DocConfig(root string) (Config, Paths) {
	source := filepath.Join(root, "Download")
	state := filepath.Join(root, "state")
	if err := os.MkdirAll(source, 0o755); err != nil {
		panic(err)
	}
	if err := os.MkdirAll(state, 0o700); err != nil {
		panic(err)
	}
	cfg := defaultConfig(root)
	cfg.Source = source
	cfg.ApkEnabled = false
	cfg.ModuleEnabled = false
	for i := range cfg.Categories {
		cfg.Categories[i].Enabled = cfg.Categories[i].ID == "doc"
		if cfg.Categories[i].ID == "doc" {
			cfg.Categories[i].Dest = filepath.Join(source, "文档")
		}
	}
	return cfg, Paths{State: state, Storage: root}
}

func TestV19RecursiveSkipsDestinationAndCleansEmptyDirs(t *testing.T) {
	root := t.TempDir()
	cfg, paths := v19DocConfig(root)
	cfg.Recursive = true
	cfg.CleanupEmptyDirs = true
	nested := filepath.Join(cfg.Source, "浏览器", "深层", "报告.pdf")
	writeTestFile(t, nested, "pdf-body")
	writeTestFile(t, filepath.Join(cfg.Source, "文档", "已整理.pdf"), "keep")
	if err := os.MkdirAll(filepath.Join(cfg.Source, "空目录", "里面"), 0o755); err != nil {
		t.Fatal(err)
	}

	files, dirs, err := scanSourcePaths(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 1 || files[0] != nested {
		t.Fatalf("递归应只找到子目录候选，目标目录必须跳过：%v", files)
	}
	items, sum, err := process(paths, cfg, false, false, nil)
	if err != nil || sum.Moved != 1 || len(items) != 1 {
		t.Fatalf("递归整理失败：sum=%+v items=%+v err=%v", sum, items, err)
	}
	if fileExists(nested) || !fileExists(filepath.Join(cfg.Source, "文档", "报告.pdf")) {
		t.Error("子目录文件没有按预期移动")
	}
	if !fileExists(filepath.Join(cfg.Source, "文档", "已整理.pdf")) {
		t.Error("目标目录里的已有文件不能被改动")
	}
	if fileExists(filepath.Join(cfg.Source, "浏览器")) || fileExists(filepath.Join(cfg.Source, "空目录")) {
		t.Error("空目录应从最深层开始清理")
	}
	if !fileExists(cfg.Source) || sum.RemovedDirs != 4 {
		t.Errorf("只能清源目录内部的空目录，removed=%d dirs=%v", sum.RemovedDirs, dirs)
	}
}

func TestV19RecursivePreviewDoesNotTouchFilesOrDirs(t *testing.T) {
	root := t.TempDir()
	cfg, paths := v19DocConfig(root)
	cfg.Recursive = true
	cfg.CleanupEmptyDirs = true
	src := filepath.Join(cfg.Source, "子目录", "预览.txt")
	writeTestFile(t, src, "preview")
	_, sum, err := process(paths, cfg, true, false, nil)
	if err != nil || sum.Moved != 1 {
		t.Fatalf("递归预览失败：%+v err=%v", sum, err)
	}
	if !fileExists(src) || !fileExists(filepath.Dir(src)) || sum.RemovedDirs != 0 {
		t.Error("预览不能移动文件或删除空目录")
	}
}

func TestV19NonRecursiveKeepsOldBehavior(t *testing.T) {
	root := t.TempDir()
	cfg, paths := v19DocConfig(root)
	writeTestFile(t, filepath.Join(cfg.Source, "子目录", "不动.pdf"), "keep")
	_, sum, err := process(paths, cfg, false, false, nil)
	if err != nil || sum.Candidates != 0 {
		t.Fatalf("默认不能进入子目录：%+v err=%v", sum, err)
	}
	if !fileExists(filepath.Join(cfg.Source, "子目录", "不动.pdf")) {
		t.Error("默认模式下子目录文件被移动")
	}
}

func TestV19SizeFilter(t *testing.T) {
	root := t.TempDir()
	cfg, paths := v19DocConfig(root)
	small := filepath.Join(cfg.Source, "小.txt")
	large := filepath.Join(cfg.Source, "大.txt")
	writeTestFile(t, small, "small")
	writeTestFile(t, large, string(make([]byte, 2048)))
	cfg.MinSizeMB = 0.001 // 约 1048 字节
	cfg.MaxSizeMB = 0.01  // 约 10485 字节
	items, sum, err := process(paths, cfg, false, false, nil)
	if err != nil || sum.Moved != 1 || len(items) != 1 || items[0].FileName != "大.txt" {
		t.Fatalf("大小过滤结果错误：sum=%+v items=%+v err=%v", sum, items, err)
	}
	if !fileExists(small) || fileExists(large) {
		t.Error("大小过滤后源文件状态错误")
	}
}

func TestV19SizeValidation(t *testing.T) {
	for name, mutate := range map[string]func(*Config){
		"负数":    func(c *Config) { c.MinSizeMB = -1 },
		"NaN":   func(c *Config) { c.MinSizeMB = math.NaN() },
		"无穷":    func(c *Config) { c.MaxSizeMB = math.Inf(1) },
		"上下限反了": func(c *Config) { c.MinSizeMB = 2; c.MaxSizeMB = 1 },
	} {
		t.Run(name, func(t *testing.T) {
			cfg := defaultConfig(t.TempDir())
			mutate(&cfg)
			if err := validateConfig(&cfg, "/sdcard"); err == nil {
				t.Error("非法大小设置必须拒绝")
			}
		})
	}
}

func TestV19OldConfigDefaultsKeepNewFeaturesOff(t *testing.T) {
	root := t.TempDir()
	state := filepath.Join(root, "state")
	if err := os.MkdirAll(state, 0o700); err != nil {
		t.Fatal(err)
	}
	cfg := defaultConfig(root)
	cfg.ApkDest = filepath.Join(root, "APK")
	cfg.ModuleDest = filepath.Join(root, "模块")
	data := []byte(`{"schema":3,"autoSort":false,"intervalSeconds":10,"settleSeconds":3,"source":"` + cfg.Source + `","apkEnabled":false,"moduleEnabled":false,"apkDest":"` + cfg.ApkDest + `","moduleDest":"` + cfg.ModuleDest + `","apkTemplate":"{name}_v{version}","moduleTemplate":"{name}_{version}","dedupe":false,"conflict":"rename","categories":[],"excludes":[],"notify":false}`)
	if err := os.WriteFile(configPath(state), data, 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := loadConfig(state, root)
	if err != nil {
		t.Fatal(err)
	}
	if got.Recursive || got.CleanupEmptyDirs || got.MinSizeMB != 0 || got.MaxSizeMB != 0 {
		t.Fatalf("旧配置升级后新功能必须保持关闭：%+v", got)
	}
}
