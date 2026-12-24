package main

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/sys/unix"
)

// Paths 是运行时目录。
type Paths struct {
	State   string
	Storage string
	Module  string
}

// Item 是一次整理中的单个文件记录。
type Item struct {
	Source   string `json:"source"`
	FileName string `json:"fileName"`
	Type     string `json:"type"`   // apk | module | image | video | audio | doc | archive | other | system
	Status   string `json:"status"` // moved | dedupe | skipped | undone | error | plan
	Reason   string `json:"reason,omitempty"`
	NewName  string `json:"newName,omitempty"`
	DestDir  string `json:"destDir,omitempty"`
	Dest     string `json:"dest,omitempty"`
	AppName  string `json:"appName,omitempty"`
	Version  string `json:"version,omitempty"`
	Size     int64  `json:"size,omitempty"`
	Replaced bool   `json:"replaced,omitempty"` // 覆盖模式：目标里的旧文件已被新文件替换
	OldSize  int64  `json:"oldSize,omitempty"`  // 被覆盖旧文件的大小
}

// Summary 汇总一次整理的结果。
type Summary struct {
	Candidates  int `json:"candidates"`
	Moved       int `json:"moved"`
	Deduped     int `json:"deduped"`
	Skipped     int `json:"skipped"`
	Failed      int `json:"failed"`
	Overwritten int `json:"overwritten"`
	RemovedDirs int `json:"removedDirs,omitempty"` // 递归整理后清理的空目录数
}

const (
	maxBaseRunes = 90  // 文件名主体最多 90 个字符
	maxNameBytes = 255 // 文件系统单个文件名上限（字节）
)

var (
	illegalChars    = regexp.MustCompile(`[\\/:*?"<>|\x00-\x1f\x7f]`)
	whitespaceChars = regexp.MustCompile(`[\t\n\r\v\f]`)
	tempSuffixes    = []string{".crdownload", ".part", ".tmp", ".temp", ".downloading", ".aria2", ".!qb", ".bc!", "~"}
)

// stripVersionPlaceholder 在版本号为空时，从模板里去掉 {version} 占位符以及紧挨着它的
// 模板装饰（如 "_v"、"-v"、" v"、"_"、"-" 和成对括号）。只处理模板本身，
// 已经代入的名字内容（比如名字本身以 _v 结尾）不会被误删。
func stripVersionPlaceholder(tpl string) string {
	const mark = "{version}"
	const seps = " _.-"
	brackets := map[byte]byte{'(': ')', '[': ']'}
	for {
		i := strings.Index(tpl, mark)
		if i < 0 {
			return tpl
		}
		left := i
		for left > 0 && strings.IndexByte(seps, tpl[left-1]) >= 0 {
			left--
		}
		if left > 0 && (tpl[left-1] == 'v' || tpl[left-1] == 'V') {
			if left == 1 || strings.IndexByte(seps, tpl[left-2]) >= 0 {
				left--
				for left > 0 && strings.IndexByte(seps, tpl[left-1]) >= 0 {
					left--
				}
			}
		}
		right := i + len(mark)
		for right < len(tpl) && strings.IndexByte(seps, tpl[right]) >= 0 {
			right++
		}
		bracketed := false
		if left > 0 && right < len(tpl) {
			if closeCh, ok := brackets[tpl[left-1]]; ok && tpl[right] == closeCh {
				bracketed = true
				left--
				right++
				for left > 0 && tpl[left-1] == ' ' {
					left--
				}
				for right < len(tpl) && tpl[right] == ' ' {
					right++
				}
			}
		}
		// 模板前后都还有内容（如 {name}_{version}_signed）时保留一个下划线连接。
		joiner := ""
		if !bracketed && left > 0 && right < len(tpl) && strings.IndexByte(" ([{", tpl[left-1]) < 0 && strings.IndexByte(" )]}", tpl[right]) < 0 {
			joiner = "_"
		}
		tpl = tpl[:left] + joiner + tpl[right:]
	}
}

// truncateBase 把文件名主体限制在 maxRunes 个字符、maxBytes 字节以内。
func truncateBase(s string, maxRunes, maxBytes int) string {
	if maxBytes < 1 {
		maxBytes = 1
	}
	var b strings.Builder
	n := 0
	for _, r := range s {
		if n >= maxRunes {
			break
		}
		l := utf8.RuneLen(r)
		if l < 1 {
			l = 1
		}
		if b.Len()+l > maxBytes {
			break
		}
		b.WriteRune(r)
		n++
	}
	out := b.String()
	if len(out) < len(s) {
		out = strings.TrimRight(out, " ._-")
	}
	return out
}

func renderBase(tpl string, m Meta, original, ext string) string {
	ver := strings.TrimSpace(m.Version)
	if ver == "" {
		// 版本为空：先在模板层面去掉 {version} 及相邻装饰，名字本身不受影响。
		tpl = stripVersionPlaceholder(tpl)
	}
	r := strings.NewReplacer(
		"{name}", m.Name,
		"{version}", ver,
		"{code}", m.Code,
		"{pkg}", m.Package,
		"{id}", m.Package,
		"{author}", m.Author,
		"{original}", original,
	)
	s := r.Replace(tpl)
	// 换行、制表等空白控制符先当作空格折叠，其余控制字符按非法字符替换成 _。
	s = whitespaceChars.ReplaceAllString(s, " ")
	s = illegalChars.ReplaceAllString(s, "_")
	s = strings.Join(strings.Fields(s), " ")
	s = strings.Trim(s, " .")
	if s == "" {
		s = sanitizeName(original)
	}
	if s == "" {
		s = "unnamed"
	}
	s = truncateBase(s, maxBaseRunes, maxNameBytes-len(ext))
	s = strings.Trim(s, " .")
	if s == "" {
		s = "unnamed"
	}
	return s
}

// renderGeneric 为图片/文档等分类渲染文件名。可用变量：
// {name} 原名（不含扩展名）、{original} 原文件名、{ext} 扩展名（不含点）、{date} 修改日期 2026-12-22。
func renderGeneric(tpl, original, ext string, mod time.Time) string {
	if strings.TrimSpace(tpl) == "" {
		tpl = "{original}"
	}
	r := strings.NewReplacer(
		"{name}", sanitizeName(original),
		"{original}", original,
		"{ext}", strings.TrimPrefix(strings.ToLower(ext), "."),
		"{date}", mod.Format("2006-01-02"),
	)
	s := r.Replace(tpl)
	s = whitespaceChars.ReplaceAllString(s, " ")
	s = illegalChars.ReplaceAllString(s, "_")
	s = strings.Join(strings.Fields(s), " ")
	s = strings.Trim(s, " .")
	if s == "" {
		s = sanitizeName(original)
	}
	if s == "" {
		s = "unnamed"
	}
	s = truncateBase(s, maxBaseRunes, maxNameBytes-len(ext))
	s = strings.Trim(s, " .")
	if s == "" {
		s = "unnamed"
	}
	return s
}

// conflictName 生成带可选冲突序号的完整文件名，并为序号预留字节空间。
// 否则一个已达 255 字节的名字再追加 " (2)" 仍会超过文件系统上限。
func conflictName(base, ext string, index int) string {
	suffix := ""
	if index > 1 {
		suffix = fmt.Sprintf(" (%d)", index)
	}
	base = truncateBase(base, maxBaseRunes, maxNameBytes-len(ext)-len(suffix))
	if base == "" {
		base = truncateBase("unnamed", maxBaseRunes, maxNameBytes-len(ext)-len(suffix))
	}
	return base + suffix + ext
}

func sanitizeName(s string) string {
	s = illegalChars.ReplaceAllString(s, "_")
	s = strings.Join(strings.Fields(s), " ")
	s = strings.Trim(s, " .")
	return s
}

func isTempOrHidden(name string) bool {
	if name == "" || strings.HasPrefix(name, ".") {
		return true
	}
	lower := strings.ToLower(name)
	for _, suf := range tempSuffixes {
		if strings.HasSuffix(lower, suf) {
			return true
		}
	}
	return false
}

type seenState struct {
	Size  int64
	Mtime int64
	First time.Time
}

type stabilityTracker struct {
	seen map[string]seenState
}

func newStabilityTracker() *stabilityTracker {
	return &stabilityTracker{seen: map[string]seenState{}}
}

// stable 判断文件是否在 settle 时间内大小和修改时间都没有变化。
func (t *stabilityTracker) stable(name string, info os.FileInfo, now time.Time, settle time.Duration) bool {
	cur := seenState{Size: info.Size(), Mtime: info.ModTime().UnixNano()}
	prev, ok := t.seen[name]
	if !ok || prev.Size != cur.Size || prev.Mtime != cur.Mtime {
		t.seen[name] = seenState{Size: cur.Size, Mtime: cur.Mtime, First: now}
		return settle <= 0
	}
	if settle <= 0 {
		t.seen[name] = seenState{Size: cur.Size, Mtime: cur.Mtime, First: prev.First}
		return true
	}
	if now.Sub(prev.First) >= settle && now.Sub(info.ModTime()) >= settle {
		return true
	}
	return false
}

func (t *stabilityTracker) prune(present map[string]bool) {
	for k := range t.seen {
		if !present[k] {
			delete(t.seen, k)
		}
	}
}

func fileExists(p string) bool {
	_, err := os.Lstat(p)
	return err == nil
}

// sameContent 判断两个文件内容是否完全相同；任何读取失败都按“不相同”处理，避免误删源文件。
func sameContent(a, b string) bool {
	ia, err := os.Stat(a)
	if err != nil || !ia.Mode().IsRegular() {
		return false
	}
	ib, err := os.Stat(b)
	if err != nil || !ib.Mode().IsRegular() || ia.Size() != ib.Size() {
		return false
	}
	ha, ok := hashFile(a)
	if !ok {
		return false
	}
	ia2, err := os.Stat(a)
	if err != nil || ia2.Size() != ia.Size() || ia2.ModTime() != ia.ModTime() {
		return false // 哈希期间源文件仍在变化，不能据此删除它
	}
	hb, ok := hashFile(b)
	if !ok {
		return false
	}
	ib2, err := os.Stat(b)
	if err != nil || ib2.Size() != ib.Size() || ib2.ModTime() != ib.ModTime() {
		return false
	}
	return ha == hb
}

func hashFile(p string) (string, bool) {
	f, err := os.Open(p)
	if err != nil {
		return "", false
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", false
	}
	return hex.EncodeToString(h.Sum(nil)), true
}

var errDestinationExists = errors.New("目标位置已存在文件")

func randomSuffix() string {
	var b [6]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("%d%d", os.Getpid(), time.Now().UnixNano())
	}
	return hex.EncodeToString(b[:])
}

// replaceFile 用 src 覆盖已存在的 dst：同盘直接 rename（原子替换），跨盘先写临时文件再原子替换。
// 旧文件在替换成功后即消失，调用方需要在历史里标记“已覆盖”，撤销也无法找回旧文件。
func replaceFile(src, dst string) error {
	if err := os.Rename(src, dst); err == nil {
		return nil
	} else if !errors.Is(err, unix.EXDEV) {
		return err
	}
	return copyReplace(src, dst)
}

// copyReplace 跨文件系统覆盖：完整写入同目录临时文件后原子替换目标，最后删除源文件。
func copyReplace(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	st, err := in.Stat()
	if err != nil || !st.Mode().IsRegular() {
		if err == nil {
			err = errors.New("源路径不是普通文件")
		}
		return err
	}
	tmp := dst + ".apksort-new-" + randomSuffix()
	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, st.Mode().Perm())
	if err != nil {
		return err
	}
	committed := false
	defer func() {
		_ = out.Close()
		if !committed {
			_ = os.Remove(tmp)
		}
	}()
	if _, err = io.Copy(out, in); err != nil {
		return err
	}
	after, statErr := in.Stat()
	if statErr != nil {
		return statErr
	}
	if after.Size() != st.Size() || !after.ModTime().Equal(st.ModTime()) {
		return errors.New("复制期间源文件发生变化，已取消本次覆盖")
	}
	if err = out.Sync(); err != nil {
		return err
	}
	if err = out.Close(); err != nil {
		return err
	}
	if err = os.Chtimes(tmp, st.ModTime(), st.ModTime()); err != nil {
		return fmt.Errorf("保留修改时间失败：%v", err)
	}
	// 到这里临时文件已完整，替换目标是一个原子操作。
	if err = os.Rename(tmp, dst); err != nil {
		return err
	}
	committed = true
	if err := os.Remove(src); err != nil {
		if _, statErr := os.Lstat(src); os.IsNotExist(statErr) {
			return nil
		}
		// 目标已经是新文件，旧文件也被替换掉了，此时不能删目标（否则新旧都没有）。
		return fmt.Errorf("新文件已覆盖目标，但删除源文件失败，下载目录仍有副本：%v", err)
	}
	return nil
}

// moveFile 原子地“移动且不覆盖”。优先使用 renameat2(RENAME_NOREPLACE)，
// 防止检查目标后、真正移动前，另一个程序刚好创建了同名文件而被覆盖。
// 老内核/不支持该调用的文件系统退回硬链接；跨设备或不能硬链接时退回 O_EXCL 复制。
func moveFile(src, dst string) error {
	err := unix.Renameat2(unix.AT_FDCWD, src, unix.AT_FDCWD, dst, unix.RENAME_NOREPLACE)
	if err == nil {
		return nil
	}
	if errors.Is(err, unix.EEXIST) {
		return errDestinationExists
	}
	if errors.Is(err, unix.EXDEV) {
		return copyThenRemove(src, dst)
	}
	if errors.Is(err, unix.ENOSYS) || errors.Is(err, unix.EINVAL) || errors.Is(err, unix.EOPNOTSUPP) || errors.Is(err, unix.EPERM) {
		if lerr := os.Link(src, dst); lerr == nil {
			if rerr := os.Remove(src); rerr != nil {
				if _, statErr := os.Lstat(src); os.IsNotExist(statErr) {
					return nil // 极少数文件系统可能已删除源但返回错误，目标完整，按成功处理。
				}
				// 源文件仍在，硬链接目标与源指向同一 inode；清掉本次新建链接不会丢数据。
				if cleanupErr := os.Remove(dst); cleanupErr != nil {
					return fmt.Errorf("删除源文件失败：%v；清理重复目标也失败：%v", rerr, cleanupErr)
				}
				return rerr
			}
			return nil
		} else if errors.Is(lerr, os.ErrExist) {
			return errDestinationExists
		} else if errors.Is(lerr, unix.EXDEV) || errors.Is(lerr, unix.EPERM) || errors.Is(lerr, unix.EOPNOTSUPP) || errors.Is(lerr, unix.ENOSYS) || errors.Is(lerr, unix.EMLINK) {
			return copyThenRemove(src, dst)
		} else {
			return lerr
		}
	}
	return err
}

// copyThenRemove 以 O_EXCL 创建目标，绝不覆盖已有文件；复制失败会清掉不完整的目标。
func copyThenRemove(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	st, err := in.Stat()
	if err != nil || !st.Mode().IsRegular() {
		if err == nil {
			err = errors.New("源路径不是普通文件")
		}
		return err
	}
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, st.Mode().Perm())
	if err != nil {
		if errors.Is(err, os.ErrExist) {
			return errDestinationExists
		}
		return err
	}
	committed := false
	defer func() {
		_ = out.Close()
		if !committed {
			_ = os.Remove(dst)
		}
	}()
	if _, err = io.Copy(out, in); err != nil {
		return err
	}
	after, statErr := in.Stat()
	if statErr != nil {
		return statErr
	}
	if after.Size() != st.Size() || !after.ModTime().Equal(st.ModTime()) {
		return errors.New("复制期间源文件发生变化，已取消本次移动")
	}
	if err = out.Sync(); err != nil {
		return err
	}
	if err = out.Close(); err != nil {
		return err
	}
	if err = os.Chtimes(dst, st.ModTime(), st.ModTime()); err != nil {
		return fmt.Errorf("保留修改时间失败：%v", err)
	}
	if err := os.Remove(src); err != nil {
		if _, statErr := os.Lstat(src); os.IsNotExist(statErr) {
			committed = true // 源实际上已不存在，完整目标就是期望的最终状态。
			return nil
		}
		// 源仍在，让 defer 清理本次创建的目标，避免界面报失败后却留下两份文件。
		return fmt.Errorf("删除源文件失败，已保留源并清理目标：%v", err)
	}
	committed = true
	return nil
}

// placeFile 把 src 放进 destDir，按 conflict 处理同名文件，并按 dedupe 处理内容相同的重复文件。
// 返回动作：moved（已移动）、overwritten（覆盖了旧文件）、skipped（跳过，源文件不动）、dedupe（内容相同，删除源文件）。
func placeFile(src, destDir, base, ext string, dedupe bool, conflict string) (dst, action string, oldSize int64, err error) {
	if err := os.MkdirAll(destDir, 0o755); err != nil {
		return "", "", 0, fmt.Errorf("无法创建目标文件夹：%v", err)
	}
	srcInfo, err := os.Stat(src)
	if err != nil {
		return "", "", 0, err
	}
	// 下载器仍可能在扫描后写文件；整理前再核对一次，变化时宁可报错也不移动。
	ensureUnchanged := func() error {
		cur, curErr := os.Stat(src)
		if curErr != nil {
			return curErr
		}
		if cur.Size() != srcInfo.Size() || cur.ModTime() != srcInfo.ModTime() {
			return errors.New("文件在整理过程中发生变化，请稍后重试")
		}
		return nil
	}
	switch conflict {
	case conflictSkip, conflictOverwrite:
		dst = filepath.Join(destDir, conflictName(base, ext, 1))
		fi, statErr := os.Lstat(dst)
		if statErr != nil && !os.IsNotExist(statErr) {
			return "", "", 0, statErr
		}
		if os.IsNotExist(statErr) {
			if err := ensureUnchanged(); err != nil {
				return "", "", 0, err
			}
			if err := moveFile(src, dst); err != nil {
				if errors.Is(err, errDestinationExists) {
					// 刚好被外部程序抢先创建：覆盖模式再试一次替换，跳过模式按跳过处理。
					if conflict == conflictOverwrite {
						if fi2, e2 := os.Lstat(dst); e2 == nil && fi2.Mode().IsRegular() {
							if err := ensureUnchanged(); err != nil {
								return "", "", 0, err
							}
							if err := replaceFile(src, dst); err != nil {
								return "", "", 0, err
							}
							return dst, "overwritten", fi2.Size(), nil
						}
					}
					return "", "skipped", 0, nil
				}
				return "", "", 0, err
			}
			return dst, "moved", 0, nil
		}
		if fi.IsDir() {
			return "", "", 0, fmt.Errorf("目标位置是同名文件夹，无法处理：%s", dst)
		}
		if dedupe && fi.Mode().IsRegular() && fi.Size() == srcInfo.Size() && sameContent(src, dst) {
			if err := ensureUnchanged(); err != nil {
				return "", "", 0, errors.New("文件在去重过程中发生变化，未删除源文件")
			}
			if err := os.Remove(src); err != nil {
				return "", "", 0, err
			}
			return dst, "dedupe", 0, nil
		}
		if conflict == conflictSkip {
			return dst, "skipped", 0, nil
		}
		if err := ensureUnchanged(); err != nil {
			return "", "", 0, err
		}
		if err := replaceFile(src, dst); err != nil {
			return "", "", 0, err
		}
		return dst, "overwritten", fi.Size(), nil
	}
	// 默认：同名自动加序号，两份都保留。
	for i := 1; i <= 999; i++ {
		name := conflictName(base, ext, i)
		dst = filepath.Join(destDir, name)
		fi, statErr := os.Lstat(dst)
		if os.IsNotExist(statErr) {
			if err := ensureUnchanged(); err != nil {
				return "", "", 0, err
			}
			if err := moveFile(src, dst); err != nil {
				if errors.Is(err, errDestinationExists) {
					continue // 外部程序刚好创建了这个名字，尝试下一个序号
				}
				return "", "", 0, err
			}
			return dst, "moved", 0, nil
		}
		if statErr != nil {
			return "", "", 0, statErr
		}
		if fi.IsDir() {
			continue
		}
		if dedupe && fi.Mode().IsRegular() && fi.Size() == srcInfo.Size() && sameContent(src, dst) {
			if err := ensureUnchanged(); err != nil {
				return "", "", 0, errors.New("文件在去重过程中发生变化，未删除源文件")
			}
			if err := os.Remove(src); err != nil {
				return "", "", 0, err
			}
			return dst, "dedupe", 0, nil
		}
	}
	return "", "", 0, errors.New("目标文件夹同名文件过多")
}

// previewDest 推算文件最终会落到的目标路径与动作。reserved 记录同一次预览里已经分配给前面条目的
// 目标路径（值为对应源文件），这样同一批里两个同名文件预览时也能依次显示 (2)、(3)，和实际整理一致。
func previewDest(destDir, base, ext, src string, dedupe bool, conflict string, reserved map[string]string) (dst, status string, oldSize int64, retErr error) {
	srcInfo, _ := os.Stat(src)
	check := func(dst string) (status string, oldSize int64, ok bool) {
		if other, exists := reserved[dst]; exists {
			if dedupe && srcInfo != nil {
				if oi, oerr := os.Stat(other); oerr == nil && oi.Size() == srcInfo.Size() && sameContent(src, other) {
					return "dedupe", 0, true
				}
			}
			return "exists", 0, true
		}
		fi, err := os.Lstat(dst)
		if os.IsNotExist(err) {
			return "", 0, false
		}
		if err != nil {
			return "", 0, false
		}
		if fi.IsDir() {
			return "dir", 0, true
		}
		if dedupe && srcInfo != nil && fi.Size() == srcInfo.Size() && sameContent(src, dst) {
			return "dedupe", 0, true
		}
		return "exists", fi.Size(), true
	}
	if conflict == conflictSkip || conflict == conflictOverwrite {
		dst = filepath.Join(destDir, conflictName(base, ext, 1))
		st, old, exists := check(dst)
		if !exists {
			return dst, "move", 0, nil
		}
		if st == "dedupe" {
			return dst, "dedupe", 0, nil
		}
		if st == "dir" {
			return dst, "error", 0, fmt.Errorf("目标位置是同名文件夹，无法处理：%s", dst)
		}
		if conflict == conflictSkip {
			return dst, "skip", 0, nil
		}
		return dst, "overwrite", old, nil
	}
	for i := 1; i <= 999; i++ {
		dst = filepath.Join(destDir, conflictName(base, ext, i))
		st, _, exists := check(dst)
		if !exists {
			return dst, "move", 0, nil
		}
		if st == "dedupe" {
			return dst, "dedupe", 0, nil
		}
	}
	return dst, "error", 0, errors.New("目标文件夹同名文件过多")
}

// destinationRoots 列出所有已启用目标根目录。递归扫描必须跳过它们，
// 否则目标位于源目录内部时，下一轮会把刚整理好的文件再次搬走。
func destinationRoots(cfg Config) []string {
	out := []string{}
	if cfg.ApkEnabled {
		out = append(out, filepath.Clean(cfg.ApkDest))
	}
	if cfg.ModuleEnabled {
		out = append(out, filepath.Clean(cfg.ModuleDest))
	}
	for _, c := range cfg.Categories {
		if c.Enabled {
			out = append(out, filepath.Clean(c.Dest))
		}
	}
	return out
}

func pathWithin(root, p string) bool {
	root = filepath.Clean(root)
	p = filepath.Clean(p)
	return p == root || strings.HasPrefix(p, root+string(os.PathSeparator))
}

func isDestinationDir(path string, roots []string) bool {
	for _, root := range roots {
		if pathWithin(root, path) {
			return true
		}
	}
	return false
}

// scanSourcePaths 返回候选文件完整路径和本次实际扫描的目录。
// 不跟随符号链接；隐藏目录、临时文件、排除规则和目标目录都不会进入。
func scanSourcePaths(cfg Config) (files []string, dirs []string, err error) {
	dirs = []string{filepath.Clean(cfg.Source)}
	if !cfg.Recursive {
		entries, readErr := os.ReadDir(cfg.Source)
		if readErr != nil {
			if os.IsNotExist(readErr) {
				return nil, nil, fmt.Errorf("源文件夹不存在：%s", cfg.Source)
			}
			return nil, nil, fmt.Errorf("无法读取源文件夹：%v", readErr)
		}
		for _, e := range entries {
			name := e.Name()
			if e.IsDir() || isTempOrHidden(name) || excludedName(name, cfg.Excludes) {
				continue
			}
			files = append(files, filepath.Join(cfg.Source, name))
		}
		sort.Strings(files)
		return files, dirs, nil
	}

	roots := destinationRoots(cfg)
	const maxRecursiveCandidates = 20000
	walkErr := filepath.WalkDir(cfg.Source, func(path string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			if path != filepath.Clean(cfg.Source) && (strings.HasPrefix(d.Name(), ".") || isDestinationDir(path, roots)) {
				return filepath.SkipDir
			}
			dirs = append(dirs, filepath.Clean(path))
			return nil
		}
		name := d.Name()
		if isTempOrHidden(name) || excludedName(name, cfg.Excludes) {
			return nil
		}
		files = append(files, path)
		if len(files) > maxRecursiveCandidates {
			return fmt.Errorf("子文件夹里的候选文件超过 %d 个，请缩小源文件夹或开启排除规则", maxRecursiveCandidates)
		}
		return nil
	})
	if walkErr != nil {
		if os.IsNotExist(walkErr) {
			return nil, nil, fmt.Errorf("源文件夹不存在：%s", cfg.Source)
		}
		return nil, nil, fmt.Errorf("无法读取源文件夹：%v", walkErr)
	}
	sort.Strings(files)
	return files, dirs, nil
}

func sizeAllowed(cfg Config, size int64) bool {
	mb := float64(size) / (1024 * 1024)
	if cfg.MinSizeMB > 0 && mb < cfg.MinSizeMB {
		return false
	}
	if cfg.MaxSizeMB > 0 && mb > cfg.MaxSizeMB {
		return false
	}
	return true
}

// cleanupEmptySourceDirs 只尝试删除本次扫描过、位于源目录内部的空目录。
// os.Remove 对非空目录会失败，因此即使扫描后又有新文件写入也不会误删内容。
func cleanupEmptySourceDirs(dirs []string, source string) int {
	ordered := append([]string(nil), dirs...)
	sort.Slice(ordered, func(i, j int) bool { return len(ordered[i]) > len(ordered[j]) })
	removed := 0
	for _, dir := range ordered {
		if filepath.Clean(dir) == filepath.Clean(source) || !pathWithin(source, dir) {
			continue
		}
		if err := os.Remove(dir); err == nil {
			removed++
		}
	}
	return removed
}

// process 扫描源文件夹并整理。dryRun=true 时只生成预览，不修改任何文件。
// auto=true 时要求文件达到稳定等待时间（由 tracker 记录）。
func process(paths Paths, cfg Config, dryRun, auto bool, tracker *stabilityTracker) (items []Item, sum Summary, err error) {
	filePaths, scannedDirs, err := scanSourcePaths(cfg)
	if err != nil {
		return nil, sum, err
	}
	now := time.Now()
	settle := time.Duration(cfg.SettleSeconds) * time.Second
	present := map[string]bool{}
	var reserved map[string]string
	if dryRun {
		reserved = map[string]string{}
	}

	// 撤销保护：撤销时放回原位的文件不再自动整理，直到文件变化或被放行。
	holds, herr := readHolds(paths.State)
	if herr != nil {
		return nil, sum, fmt.Errorf("读取撤销保护失败，已停止整理：%v", herr)
	}
	holdMap := make(map[string]Hold, len(holds))
	for _, h := range holds {
		holdMap[h.Path] = h
	}
	holdsChanged := false

	catMap := make(map[string]CategoryConfig, len(cfg.Categories))
	for _, c := range cfg.Categories {
		catMap[c.ID] = c
	}
	catEnabled := func(id string) bool {
		c, ok := catMap[id]
		return ok && c.Enabled
	}

	// 递归模式保留原来的类型筛选，避免为不启用的类型解析 APK/zip。
	names := make([]string, 0, len(filePaths))
	for _, full := range filePaths {
		name := filepath.Base(full)
		ext := strings.ToLower(filepath.Ext(name))
		switch {
		case ext == ".apk":
			if cfg.ApkEnabled {
				names = append(names, full)
			}
		case ext == ".zip":
			// 模块整理或压缩包分类任一开启都需要读一下，避免把模块包当普通压缩包搬走。
			if cfg.ModuleEnabled || catEnabled("archive") {
				names = append(names, full)
			}
		default:
			if def, ok := categoryForExt(ext); ok {
				if catEnabled(def.ID) {
					names = append(names, full)
				}
			} else if catEnabled("other") {
				names = append(names, full)
			}
		}
	}

	for _, full := range names {
		name := filepath.Base(full)
		info, statErr := os.Lstat(full)
		if statErr != nil || !info.Mode().IsRegular() {
			continue
		}
		present[full] = true
		if !sizeAllowed(cfg, info.Size()) {
			continue // 大小过滤与关闭类型一样：不动文件，也不撤销已有保护
		}
		if h, ok := holdMap[full]; ok {
			if h.Size == info.Size() && h.Mtime == info.ModTime().UnixNano() {
				continue // 受撤销保护，跳过
			}
			delete(holdMap, full) // 文件已变化（比如重新下载），自动解除保护
			holdsChanged = true
		}
		if auto && tracker != nil && !tracker.stable(full, info, now, settle) {
			continue
		}
		ext := strings.ToLower(filepath.Ext(name))
		original := strings.TrimSuffix(name, filepath.Ext(name))

		switch {
		case ext == ".apk" && cfg.ApkEnabled:
			meta, perr := parseAPK(full)
			if perr != nil {
				it := Item{Source: full, FileName: name, Type: "apk", Status: "error", Reason: "APK 解析失败，未改动：" + perr.Error(), Size: info.Size()}
				items = append(items, it)
				sum.Candidates++
				sum.Failed++
				continue
			}
			meta.Original = original
			base := renderBase(cfg.ApkTemplate, meta, original, ".apk")
			items = append(items, Item{Source: full, FileName: name, Type: "apk", NewName: base + ".apk", DestDir: cfg.ApkDest, AppName: meta.Name, Version: meta.Version, Size: info.Size()})
			sum.Candidates++
			handleItem(&items[len(items)-1], &sum, cfg, dryRun, reserved)
			if reserved != nil && items[len(items)-1].Dest != "" && items[len(items)-1].Status == "plan" {
				reserved[items[len(items)-1].Dest] = items[len(items)-1].Source
			}

		case ext == ".zip":
			info2, zerr := parseModuleZip(full)
			if zerr != nil {
				if cfg.ModuleEnabled {
					items = append(items, Item{Source: full, FileName: name, Type: "module", Status: "error", Reason: "模块 zip 解析失败，未改动：" + zerr.Error(), Size: info.Size()})
					sum.Candidates++
					sum.Failed++
				}
				continue
			}
			if info2 != nil {
				// 根目录有 module.prop：只按模块处理；模块整理关闭时保持不动，不当作压缩包。
				if !cfg.ModuleEnabled {
					continue
				}
				meta := Meta{Name: info2.Name, Version: info2.Version, Code: info2.VersionCode, Package: info2.ID, Author: info2.Author, Original: original}
				base := renderBase(cfg.ModuleTemplate, meta, original, ".zip")
				items = append(items, Item{Source: full, FileName: name, Type: "module", NewName: base + ".zip", DestDir: cfg.ModuleDest, AppName: info2.Name, Version: info2.Version, Size: info.Size()})
			} else {
				cat, ok := catMap["archive"]
				if !ok || !cat.Enabled {
					continue // 普通 zip，压缩包分类没开，直接忽略
				}
				base := renderGeneric(cat.Template, original, ".zip", info.ModTime())
				items = append(items, Item{Source: full, FileName: name, Type: "archive", NewName: base + ".zip", DestDir: categoryDest(cat, info.ModTime()), Size: info.Size()})
			}
			sum.Candidates++
			handleItem(&items[len(items)-1], &sum, cfg, dryRun, reserved)
			if reserved != nil && items[len(items)-1].Dest != "" && items[len(items)-1].Status == "plan" {
				reserved[items[len(items)-1].Dest] = items[len(items)-1].Source
			}

		default:
			catID := "other"
			if def, ok := categoryForExt(ext); ok {
				catID = def.ID
			}
			cat, ok := catMap[catID]
			if !ok || !cat.Enabled {
				continue
			}
			base := renderGeneric(cat.Template, original, ext, info.ModTime())
			destDir := categoryDest(cat, info.ModTime())
			items = append(items, Item{Source: full, FileName: name, Type: catID, NewName: base + filepath.Ext(name), DestDir: destDir, Size: info.Size()})
			sum.Candidates++
			handleItem(&items[len(items)-1], &sum, cfg, dryRun, reserved)
			if reserved != nil && items[len(items)-1].Dest != "" && items[len(items)-1].Status == "plan" {
				reserved[items[len(items)-1].Dest] = items[len(items)-1].Source
			}
		}
	}
	// 清理已经不在磁盘上的源目录保护记录；未扫描到的文件（如暂时关闭了该类整理）不清理。
	for p := range holdMap {
		scanned := filepath.Dir(p) == cfg.Source || (cfg.Recursive && pathWithin(cfg.Source, p))
		if scanned {
			if _, statErr := os.Lstat(p); os.IsNotExist(statErr) {
				delete(holdMap, p)
				holdsChanged = true
			}
			// 权限不足、I/O 错误等暂时性异常必须保留保护，不能当作文件已删除。
		}
	}
	if holdsChanged && !dryRun {
		remaining := make([]Hold, 0, len(holdMap))
		for _, h := range holdMap {
			remaining = append(remaining, h)
		}
		if saveErr := saveHolds(paths.State, remaining); saveErr != nil {
			items = append(items, Item{Source: holdsPath(paths.State), FileName: "撤销保护状态", Type: "system", Status: "error", Reason: "撤销保护状态保存失败：" + saveErr.Error()})
			sum.Failed++
		}
	}
	if tracker != nil {
		tracker.prune(present)
	}
	if !dryRun && cfg.Recursive && cfg.CleanupEmptyDirs {
		sum.RemovedDirs = cleanupEmptySourceDirs(scannedDirs, cfg.Source)
	}
	return items, sum, nil
}

// excludedName 判断文件名是否命中排除规则（不区分大小写，只匹配文件名）。
func excludedName(name string, patterns []string) bool {
	if len(patterns) == 0 {
		return false
	}
	lower := strings.ToLower(name)
	for _, pat := range patterns {
		if ok, err := path.Match(strings.ToLower(pat), lower); err == nil && ok {
			return true
		}
	}
	return false
}

// categoryDest 按分类的日期子文件夹设置算出最终目标目录。
func categoryDest(cat CategoryConfig, mod time.Time) string {
	switch cat.DateFolders {
	case "year":
		return filepath.Join(cat.Dest, mod.Format("2006"))
	case "month":
		return filepath.Join(cat.Dest, mod.Format("2006-01"))
	default:
		return cat.Dest
	}
}

// handleItem 根据 dryRun 计算或执行单个条目的移动。
func handleItem(it *Item, sum *Summary, cfg Config, dryRun bool, reserved map[string]string) {
	ext := filepath.Ext(it.NewName)
	base := strings.TrimSuffix(it.NewName, ext)
	if dryRun {
		dst, st, oldSize, perr := previewDest(it.DestDir, base, ext, it.Source, cfg.Dedupe, cfg.Conflict, reserved)
		it.Dest = dst
		it.NewName = filepath.Base(dst) // 预览就把同名冲突的 (2) 序号显示出来
		if perr != nil {
			it.Status = "error"
			it.Reason = "预览目标失败：" + perr.Error()
			sum.Failed++
			return
		}
		it.Status = "plan"
		switch st {
		case "dedupe":
			it.Reason = "目标里已有相同文件，将去重（删除重复下载）"
			sum.Deduped++
		case "skip":
			it.Reason = "目标已有同名文件，将跳过（源文件保持不动）"
			sum.Skipped++
		case "overwrite":
			it.Replaced = true
			it.OldSize = oldSize
			it.Reason = "将覆盖目标里的同名旧文件（旧文件不再保留）"
			sum.Moved++
			sum.Overwritten++
		default:
			it.Reason = "将重命名并移动"
			sum.Moved++
		}
		return
	}
	dst, action, oldSize, err := placeFile(it.Source, it.DestDir, base, ext, cfg.Dedupe, cfg.Conflict)
	if err != nil {
		it.Status = "error"
		it.Reason = "移动失败：" + err.Error()
		sum.Failed++
		return
	}
	it.Dest = dst
	it.NewName = filepath.Base(dst) // 实际落盘名字（含冲突时追加的序号）
	switch action {
	case "dedupe":
		it.Status = "dedupe"
		it.Reason = "目标文件夹里已有相同文件，已删除重复下载"
		sum.Deduped++
	case "skipped":
		it.Status = "skipped"
		it.Reason = "目标文件夹已有同名文件，按设置跳过，源文件保持在下载目录"
		sum.Skipped++
	case "overwritten":
		it.Status = "moved"
		it.Replaced = true
		it.OldSize = oldSize
		it.Reason = "已用新文件覆盖目标里的同名旧文件（旧文件不再保留）"
		sum.Moved++
		sum.Overwritten++
	default:
		it.Status = "moved"
		sum.Moved++
	}
}
