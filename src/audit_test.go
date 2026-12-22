package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"
)

func TestConflictNameAndLongNameMove(t *testing.T) {
	base := strings.Repeat("长", 90)
	for _, i := range []int{1, 2, 99, 999} {
		name := conflictName(base, ".zip", i)
		if len(name) > maxNameBytes || !utf8.ValidString(name) {
			t.Fatalf("序号 %d 生成非法长文件名：%d 字节", i, len(name))
		}
	}
	root := t.TempDir()
	dest := filepath.Join(root, "dest")
	if err := os.MkdirAll(dest, 0o755); err != nil {
		t.Fatal(err)
	}
	first := filepath.Join(dest, conflictName(base, ".zip", 1))
	if err := os.WriteFile(first, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(root, "source.zip")
	if err := os.WriteFile(src, []byte("new"), 0o644); err != nil {
		t.Fatal(err)
	}
	dst, action, _, err := placeFile(src, dest, base, ".zip", false, conflictRename)
	if err != nil || action != "moved" {
		t.Fatalf("长名冲突移动失败：%q %q %v", dst, action, err)
	}
	if len(filepath.Base(dst)) > maxNameBytes || !strings.HasSuffix(filepath.Base(dst), " (2).zip") {
		t.Errorf("长名应截短后追加序号：%q（%d 字节）", filepath.Base(dst), len(filepath.Base(dst)))
	}
	if got, _ := os.ReadFile(dst); string(got) != "new" {
		t.Errorf("移动后的内容错误：%q", got)
	}
}

func TestMoveFileNeverOverwrites(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "src.apk")
	dst := filepath.Join(dir, "dst.apk")
	os.WriteFile(src, []byte("source"), 0o644)
	os.WriteFile(dst, []byte("destination"), 0o644)
	if err := moveFile(src, dst); !errors.Is(err, errDestinationExists) {
		t.Fatalf("已存在目标应返回冲突而不是覆盖：%v", err)
	}
	if got, _ := os.ReadFile(src); string(got) != "source" {
		t.Error("冲突后源文件被改动")
	}
	if got, _ := os.ReadFile(dst); string(got) != "destination" {
		t.Error("冲突后目标文件被覆盖")
	}
	if err := copyThenRemove(src, dst); !errors.Is(err, errDestinationExists) {
		t.Fatalf("O_EXCL 复制同样不能覆盖：%v", err)
	}
	if err := os.Remove(dst); err != nil {
		t.Fatal(err)
	}
	mtime := time.Unix(1700000000, 123456789)
	os.Chtimes(src, mtime, mtime)
	if err := moveFile(src, dst); err != nil {
		t.Fatalf("正常移动失败：%v", err)
	}
	if fileExists(src) {
		t.Error("移动成功后源文件仍存在")
	}
	got, err := os.ReadFile(dst)
	if err != nil || string(got) != "source" {
		t.Errorf("移动后目标内容错误：%q %v", got, err)
	}
}

func TestCopyThenRemove(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "src.zip")
	dst := filepath.Join(dir, "out", "dst.zip")
	os.WriteFile(src, []byte("payload"), 0o640)
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		t.Fatal(err)
	}
	mtime := time.Unix(1600000000, 0)
	os.Chtimes(src, mtime, mtime)
	if err := copyThenRemove(src, dst); err != nil {
		t.Fatalf("跨设备复制逻辑失败：%v", err)
	}
	got, _ := os.ReadFile(dst)
	if string(got) != "payload" || fileExists(src) {
		t.Errorf("复制结果错误：%q，源存在=%v", got, fileExists(src))
	}
	fi, _ := os.Stat(dst)
	if !fi.ModTime().Equal(mtime) {
		t.Errorf("mtime 未保留：%v != %v", fi.ModTime(), mtime)
	}
}

func TestTooManyConflictsPreviewAndMove(t *testing.T) {
	root := t.TempDir()
	dest := filepath.Join(root, "dest")
	os.MkdirAll(dest, 0o755)
	for i := 1; i <= 999; i++ {
		if err := os.WriteFile(filepath.Join(dest, conflictName("X", ".zip", i)), []byte(strconv.Itoa(i)), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	src := filepath.Join(root, "source.zip")
	os.WriteFile(src, []byte("new"), 0o644)
	if _, status, _, err := previewDest(dest, "X", ".zip", src, false, conflictRename, nil); status != "error" || err == nil {
		t.Errorf("999 个重名后预览应明确失败：status=%q err=%v", status, err)
	}
	if _, _, _, err := placeFile(src, dest, "X", ".zip", false, conflictRename); err == nil {
		t.Error("999 个重名后实际整理应报错")
	}
	if !fileExists(src) {
		t.Error("整理失败后源文件不应消失")
	}
}

func TestModulePropOversizeAndLongLine(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "oversize.zip")
	writeZip(t, p, map[string]string{"module.prop": "id=valid\nname=valid\n# " + strings.Repeat("x", 70*1024)})
	if _, err := parseModuleZip(p); err == nil {
		t.Error("超过 64KB 的 module.prop 应明确报错，不能使用截断内容")
	}
	p = filepath.Join(dir, "longline.zip")
	writeZip(t, p, map[string]string{"module.prop": "id=" + strings.Repeat("x", 70*1024)})
	if _, err := parseModuleZip(p); err == nil {
		t.Error("超长行导致 Scanner 错误时应返回错误")
	}
}

func TestCorruptStateStopsUnsafeOperations(t *testing.T) {
	root := t.TempDir()
	state := filepath.Join(root, "state")
	source := filepath.Join(root, "Download")
	dest := filepath.Join(root, "out")
	os.MkdirAll(state, 0o700)
	os.MkdirAll(source, 0o755)
	mod := filepath.Join(source, "a.zip")
	writeZip(t, mod, map[string]string{"module.prop": "id=a\nname=A\nversion=1\n"})
	cfg := defaultConfig(root)
	cfg.Source = source
	cfg.ApkEnabled = false
	cfg.ModuleDest = dest
	cfg.AutoSort = false
	os.WriteFile(holdsPath(state), []byte("broken"), 0o600)
	if _, _, err := process(Paths{State: state}, cfg, false, false, nil); err == nil {
		t.Error("保护文件损坏时必须停止整理")
	}
	if !fileExists(mod) || fileExists(filepath.Join(dest, "A_1.zip")) {
		t.Error("保护文件损坏时不应移动源文件")
	}
	// 用户明确选择“全部放行”可以重建损坏的保护文件。
	if _, err := releaseHolds(state, "", true); err != nil {
		t.Fatalf("全部放行应能修复损坏的保护文件：%v", err)
	}
	if _, err := readHolds(state); err != nil {
		t.Errorf("重建后保护文件仍损坏：%v", err)
	}

	os.WriteFile(historyPath(state), []byte("broken"), 0o600)
	if ok, err := recordRun(state, "manual", []Item{{Status: "moved"}}, Summary{Moved: 1}, 1, 2); ok || err == nil {
		t.Errorf("历史损坏时不能静默覆盖：ok=%v err=%v", ok, err)
	}
	if _, err := undoLast(state); err == nil {
		t.Error("历史损坏时不能凭空执行撤销")
	}
	data, _ := os.ReadFile(historyPath(state))
	if string(data) != "broken" {
		t.Error("读取失败不应自动覆盖原历史文件")
	}
}

func TestAtomicConfigWritesConcurrent(t *testing.T) {
	state := t.TempDir()
	const n = 24
	var wg sync.WaitGroup
	errs := make(chan error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			cfg := defaultConfig("/sdcard")
			cfg.IntervalSeconds = 3 + i
			if err := saveConfig(state, cfg); err != nil {
				errs <- err
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Errorf("并发保存配置失败：%v", err)
	}
	data, err := os.ReadFile(configPath(state))
	if err != nil {
		t.Fatal(err)
	}
	var cfg Config
	if err := json.Unmarshal(data, &cfg); err != nil {
		t.Fatalf("并发写入产生损坏 JSON：%v", err)
	}
	if cfg.IntervalSeconds < 3 || cfg.IntervalSeconds >= 3+n {
		t.Errorf("最终配置不是任何一次完整写入：%+v", cfg)
	}
	entries, _ := os.ReadDir(state)
	for _, e := range entries {
		if strings.Contains(e.Name(), ".tmp-") {
			t.Errorf("临时文件未清理：%s", e.Name())
		}
	}
}

func TestNormalizePathRejectsControlCharacters(t *testing.T) {
	for _, p := range []string{"/sdcard/a\x00b", "/sdcard/a\nb", "/sdcard/a\tb"} {
		if _, err := normalizePath(p, "/sdcard"); err == nil {
			t.Errorf("控制字符路径应被拒绝：%q", p)
		}
	}
}
