package main

import (
	"os"
	"path/filepath"
	"strconv"
	"testing"
)

// 源目录不可写时，跨设备复制已经创建目标、但删除源会失败。
// 正确行为是保留源并清理本次创建的目标，不能静默留下两份文件。
func TestCopySourceRemoveFailureRollsBackDestination(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root 无法模拟目录权限拒绝")
	}
	root := t.TempDir()
	srcDir := filepath.Join(root, "source")
	dstDir := filepath.Join(root, "dest")
	if err := os.MkdirAll(srcDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dstDir, 0o755); err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(srcDir, "a.zip")
	dst := filepath.Join(dstDir, "a.zip")
	if err := os.WriteFile(src, []byte("payload"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(srcDir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(srcDir, 0o755) })

	if err := copyThenRemove(src, dst); err == nil {
		t.Fatal("源目录不可写时应返回删除源失败")
	}
	if !fileExists(src) {
		t.Fatal("删除失败后源文件必须仍在")
	}
	if fileExists(dst) {
		t.Fatal("删除源失败时不应留下重复的目标文件")
	}
}

// holds.json 损坏时，撤销必须在移动任何文件之前停止。
func TestUndoCorruptHoldsDoesNotRestoreFiles(t *testing.T) {
	root := t.TempDir()
	state := filepath.Join(root, "state")
	srcDir := filepath.Join(root, "Download")
	dstDir := filepath.Join(root, "out")
	if err := os.MkdirAll(state, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(srcDir, 0o755); err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(srcDir, "a.zip")
	if err := os.WriteFile(src, []byte("data"), 0o644); err != nil {
		t.Fatal(err)
	}
	dst, action, _, err := placeFile(src, dstDir, "A", ".zip", false, conflictRename)
	if err != nil || action != "moved" {
		t.Fatalf("准备文件失败：%v", err)
	}
	item := Item{Source: src, FileName: "a.zip", Type: "module", Status: "moved", Dest: dst}
	if ok, err := recordRun(state, "manual", []Item{item}, Summary{Candidates: 1, Moved: 1}, 1, 2); err != nil || !ok {
		t.Fatalf("准备历史失败：ok=%v err=%v", ok, err)
	}
	if err := os.WriteFile(holdsPath(state), []byte("broken"), 0o600); err != nil {
		t.Fatal(err)
	}

	res, err := undoLast(state)
	if err == nil || res.Restored != 0 {
		t.Fatalf("保护文件损坏应在恢复前报错：res=%+v err=%v", res, err)
	}
	if !fileExists(dst) || fileExists(src) {
		t.Fatal("保护文件损坏时不能先把文件移回源目录")
	}
	h := loadHistory(state)
	if len(h.Runs) != 1 || h.Runs[0].Items[0].Status != "moved" || h.Runs[0].Undone {
		t.Fatalf("失败撤销不能改历史状态：%+v", h.Runs)
	}
}

// 目录只有读权限、没有进入权限时，能列出名字但 Lstat 子文件会失败。
// 这种暂时性错误不能当成“文件不存在”而清掉撤销保护。
func TestProcessPreservesHoldOnStatError(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root 无法模拟目录权限拒绝")
	}
	root := t.TempDir()
	state := filepath.Join(root, "state")
	srcDir := filepath.Join(root, "Download")
	if err := os.MkdirAll(state, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(srcDir, 0o755); err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(srcDir, "protected.zip")
	writeZip(t, src, map[string]string{"module.prop": "id=p\nname=P\nversion=1\n"})
	if err := saveHolds(state, []Hold{{Path: src, Size: 1, Mtime: 1, Time: 1}}); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(srcDir, 0o444); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(srcDir, 0o755) })

	cfg := defaultConfig(root)
	cfg.Source = srcDir
	cfg.ApkEnabled = false
	cfg.ModuleDest = filepath.Join(root, "out")
	if _, _, err := process(Paths{State: state}, cfg, false, false, nil); err != nil {
		t.Fatalf("暂时无法 stat 文件不应破坏整次扫描：%v", err)
	}
	if err := os.Chmod(srcDir, 0o755); err != nil {
		t.Fatal(err)
	}
	holds, err := readHolds(state)
	if err != nil {
		t.Fatal(err)
	}
	if len(holds) != 1 || holds[0].Path != src {
		t.Fatalf("stat 暂时失败不能清空撤销保护：%+v", holds)
	}
}

// 文件已移动后保护状态保存失败也必须进入结果，不能静默忽略；
// 调用方仍可正常保存整理历史，用户能看到哪一步出了问题。
func TestProcessReportsHoldSaveFailure(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root 无法模拟目录权限拒绝")
	}
	root := t.TempDir()
	state := filepath.Join(root, "state")
	srcDir := filepath.Join(root, "Download")
	dstDir := filepath.Join(root, "out")
	if err := os.MkdirAll(state, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(srcDir, 0o755); err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(srcDir, "changed.zip")
	writeZip(t, src, map[string]string{"module.prop": "id=c\nname=Changed\nversion=1\n"})
	// 故意使用不匹配的元数据，让本次扫描解除旧保护。
	if err := saveHolds(state, []Hold{{Path: src, Size: 1, Mtime: 1, Time: 1}}); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(state, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(state, 0o700) })

	cfg := defaultConfig(root)
	cfg.Source = srcDir
	cfg.ApkEnabled = false
	cfg.ModuleDest = dstDir
	items, sum, err := process(Paths{State: state}, cfg, false, false, nil)
	if err != nil {
		t.Fatalf("保护保存失败不能把已发生的移动伪装成未执行：%v", err)
	}
	if sum.Moved != 1 || sum.Failed != 1 {
		t.Fatalf("移动与保护保存失败都应计入结果：%+v", sum)
	}
	if !fileExists(filepath.Join(dstDir, "Changed_1.zip")) {
		t.Fatal("实际移动结果应保持完整")
	}
	found := false
	for _, it := range items {
		if it.Type == "system" && it.Status == "error" {
			found = true
		}
	}
	if !found {
		t.Fatalf("结果中必须包含撤销保护保存失败提示：%+v", items)
	}
}

// 大批量撤销必须完整恢复并更新已有保护，而不是新增重复记录。
func TestUndoBatchManyFiles(t *testing.T) {
	root := t.TempDir()
	state := filepath.Join(root, "state")
	srcDir := filepath.Join(root, "Download")
	dstDir := filepath.Join(root, "out")
	if err := os.MkdirAll(state, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(srcDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dstDir, 0o755); err != nil {
		t.Fatal(err)
	}
	const total = 120
	items := make([]Item, 0, total)
	for i := 0; i < total; i++ {
		name := strconv.Itoa(i) + ".zip"
		src := filepath.Join(srcDir, name)
		dst := filepath.Join(dstDir, "M_"+strconv.Itoa(i)+".zip")
		if err := os.WriteFile(dst, []byte(name), 0o644); err != nil {
			t.Fatal(err)
		}
		items = append(items, Item{Source: src, FileName: name, Type: "module", Status: "moved", Dest: dst})
	}
	if ok, err := recordRun(state, "manual", items, Summary{Candidates: total, Moved: total}, 1, 2); err != nil || !ok {
		t.Fatalf("写入批量历史失败：ok=%v err=%v", ok, err)
	}
	// 已有一条旧保护时，恢复同路径应更新而不是追加成两条。
	if err := saveHolds(state, []Hold{{Path: items[0].Source, Size: 1, Mtime: 1, Time: 1}}); err != nil {
		t.Fatal(err)
	}
	res, err := undoLast(state)
	if err != nil || res.Restored != total || res.Conflicted != 0 || res.Failed != 0 {
		t.Fatalf("批量撤销失败：res=%+v err=%v", res, err)
	}
	holds, err := readHolds(state)
	if err != nil || len(holds) != total {
		t.Fatalf("批量保护记录数量错误：len=%d err=%v", len(holds), err)
	}
	for _, it := range items {
		if !fileExists(it.Source) || fileExists(it.Dest) {
			t.Fatalf("批量恢复路径错误：%s", it.Source)
		}
	}
	h := loadHistory(state)
	if len(h.Runs) != 1 || !h.Runs[0].Undone || h.Runs[0].UndoRestored != total {
		t.Fatalf("批量撤销历史状态错误：%+v", h.Runs)
	}
}
