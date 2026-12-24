package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

const configSchema = 3

// 同名文件的处理方式。
const (
	conflictRename    = "rename"    // 自动加编号，两份都保留
	conflictOverwrite = "overwrite" // 用新文件覆盖目标里的旧文件
	conflictSkip      = "skip"      // 目标已有同名文件时不动，源文件留在下载目录
)

// categoryDef 是内置的文件分类。Exts 为空表示“其余所有文件”。
type categoryDef struct {
	ID       string
	Label    string
	Folder   string
	Template string
	Exts     []string
}

var categoryDefs = []categoryDef{
	{"image", "图片", "图片", "{original}", []string{".jpg", ".jpeg", ".png", ".gif", ".webp", ".bmp", ".heic", ".heif", ".avif", ".dng"}},
	{"video", "视频", "视频", "{original}", []string{".mp4", ".mkv", ".mov", ".avi", ".wmv", ".flv", ".webm", ".m4v", ".3gp", ".ts", ".m2ts"}},
	{"audio", "音频", "音频", "{original}", []string{".mp3", ".flac", ".wav", ".aac", ".ogg", ".m4a", ".opus", ".ape", ".wma", ".amr"}},
	{"doc", "文档", "文档", "{original}", []string{".pdf", ".doc", ".docx", ".xls", ".xlsx", ".ppt", ".pptx", ".txt", ".md", ".csv", ".epub", ".mobi", ".azw3", ".rtf", ".odt", ".ods"}},
	{"archive", "压缩包", "压缩包", "{original}", []string{".zip", ".7z", ".rar", ".tar", ".gz", ".bz2", ".xz", ".tgz", ".iso"}},
	{"other", "其他文件", "其他", "{original}", nil},
}

func categoryByID(id string) (categoryDef, bool) {
	for _, d := range categoryDefs {
		if d.ID == id {
			return d, true
		}
	}
	return categoryDef{}, false
}

// categoryForExt 按扩展名找分类；.apk 与模块 zip 有专门流程，不在这里匹配。
func categoryForExt(ext string) (categoryDef, bool) {
	if ext == ".apk" || ext == ".zip" {
		return categoryDef{}, false
	}
	for _, d := range categoryDefs {
		for _, e := range d.Exts {
			if e == ext {
				return d, true
			}
		}
	}
	return categoryDef{}, false
}

// CategoryConfig 是单个分类的开关、目标文件夹与命名模板。
type CategoryConfig struct {
	ID          string `json:"id"`
	Enabled     bool   `json:"enabled"`
	Dest        string `json:"dest"`
	Template    string `json:"template"`
	DateFolders string `json:"dateFolders"` // "" 不分；"year" 按年；"month" 按年月
}

// Config 是用户可修改的全部设置，保存在 /data/adb/apksort/config.json。
type Config struct {
	Schema           int              `json:"schema"`
	AutoSort         bool             `json:"autoSort"`
	IntervalSeconds  int              `json:"intervalSeconds"`
	SettleSeconds    int              `json:"settleSeconds"`
	Source           string           `json:"source"`
	ApkEnabled       bool             `json:"apkEnabled"`
	ApkDest          string           `json:"apkDest"`
	ApkTemplate      string           `json:"apkTemplate"`
	ModuleEnabled    bool             `json:"moduleEnabled"`
	ModuleDest       string           `json:"moduleDest"`
	ModuleTemplate   string           `json:"moduleTemplate"`
	Dedupe           bool             `json:"dedupe"`
	Conflict         string           `json:"conflict"`
	Categories       []CategoryConfig `json:"categories"`
	Excludes         []string         `json:"excludes"`
	Notify           bool             `json:"notify"`
	Recursive        bool             `json:"recursive"`        // 是否扫描源目录的子文件夹；默认关，保持旧行为
	CleanupEmptyDirs bool             `json:"cleanupEmptyDirs"` // 递归整理后删除源目录内部的空文件夹
	MinSizeMB        float64          `json:"minSizeMB"`        // 0 表示不限制
	MaxSizeMB        float64          `json:"maxSizeMB"`        // 0 表示不限制
}

func defaultCategories(storage string) []CategoryConfig {
	root := strings.TrimRight(storage, "/")
	if root == "" {
		root = "/sdcard"
	}
	out := make([]CategoryConfig, 0, len(categoryDefs))
	for _, d := range categoryDefs {
		out = append(out, CategoryConfig{ID: d.ID, Enabled: false, Dest: root + "/Download/" + d.Folder, Template: d.Template})
	}
	return out
}

func defaultConfig(storage string) Config {
	root := strings.TrimRight(storage, "/")
	if root == "" {
		root = "/sdcard"
	}
	return Config{
		Schema:          configSchema,
		AutoSort:        true,
		IntervalSeconds: 10,
		SettleSeconds:   3,
		Source:          root + "/Download",
		ApkEnabled:      true,
		ApkDest:         root + "/Download/APK",
		ApkTemplate:     "{name}_v{version}",
		ModuleEnabled:   true,
		ModuleDest:      root + "/Download/模块",
		ModuleTemplate:  "{name}_{version}",
		Dedupe:          false,
		Conflict:        conflictRename,
		Categories:      defaultCategories(root),
		Excludes:        []string{},
		Notify:          false,
	}
}

func configPath(state string) string { return filepath.Join(state, "config.json") }

// loadConfig 读取并校验配置；文件不存在时返回默认配置但不写入。
func loadConfig(state, storage string) (Config, error) {
	cfg := defaultConfig(storage)
	data, err := os.ReadFile(configPath(state))
	if err != nil {
		if os.IsNotExist(err) {
			return cfg, nil
		}
		return cfg, err
	}
	if err := json.Unmarshal(data, &cfg); err != nil {
		return cfg, fmt.Errorf("配置文件格式错误：%v", err)
	}
	migrateConfig(&cfg, storage)
	if err := validateConfig(&cfg, storage); err != nil {
		return cfg, err
	}
	return cfg, nil
}

// migrateConfig 把旧版配置升级到当前结构，保留用户已有设置：
// v1 没有同名处理与分类，升级后补默认值（加编号、分类全关），不改变原有整理行为。
func migrateConfig(cfg *Config, storage string) {
	if cfg.Schema < configSchema {
		if cfg.Conflict == "" {
			cfg.Conflict = conflictRename
		}
		if len(cfg.Categories) == 0 {
			cfg.Categories = defaultCategories(storage)
		}
		cfg.Schema = configSchema
	}
	if cfg.Conflict == "" {
		cfg.Conflict = conflictRename
	}
	if cfg.Excludes == nil {
		cfg.Excludes = []string{}
	}
	// 补齐缺失分类、丢弃未知分类，保证以后新增分类时旧配置也能直接用。
	byID := make(map[string]CategoryConfig, len(cfg.Categories))
	for _, c := range cfg.Categories {
		byID[c.ID] = c
	}
	out := make([]CategoryConfig, 0, len(categoryDefs))
	for _, d := range categoryDefs {
		if c, ok := byID[d.ID]; ok {
			if strings.TrimSpace(c.Template) == "" {
				c.Template = d.Template
			}
			out = append(out, c)
		} else {
			out = append(out, CategoryConfig{ID: d.ID, Dest: strings.TrimRight(storage, "/") + "/Download/" + d.Folder, Template: d.Template})
		}
	}
	cfg.Categories = out
}

func saveConfig(state string, cfg Config) error {
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	return atomicWriteFile(configPath(state), append(data, '\n'), 0o600)
}

// normalizePath 统一路径写法，拒绝相对路径与 .. 路径段。
func normalizePath(raw, storage string) (string, error) {
	p := strings.TrimSpace(raw)
	if p == "" {
		return "", errors.New("路径不能为空")
	}
	if strings.IndexFunc(p, func(r rune) bool { return r < 32 || r == 127 }) >= 0 {
		return "", errors.New("路径不能包含控制字符")
	}
	if !strings.HasPrefix(p, "/") {
		return "", fmt.Errorf("必须是绝对路径：%s", raw)
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == ".." || seg == "." {
			return "", fmt.Errorf("路径不能包含 . 或 ..：%s", raw)
		}
	}
	p = path.Clean(p)
	if p == "/" {
		return "", errors.New("不能使用根目录")
	}
	// 模拟存储别名统一成 /sdcard（仅在真实设备根为 /sdcard 时）。
	if strings.TrimRight(storage, "/") == "/sdcard" {
		for _, alias := range []string{"/storage/emulated/0", "/storage/self/primary"} {
			if p == alias {
				p = "/sdcard"
			} else if strings.HasPrefix(p, alias+"/") {
				p = "/sdcard" + p[len(alias):]
			}
		}
	}
	return p, nil
}

func insideSystemDir(p string) bool {
	for _, bad := range []string{"/system", "/system_ext", "/vendor", "/product", "/proc", "/sys", "/dev", "/data", "/odm", "/apex", "/cache", "/metadata", "/mnt/vendor", "/etc", "/root", "/boot", "/sbin", "/bin", "/usr", "/lib", "/lib64"} {
		if p == bad || strings.HasPrefix(p, bad+"/") {
			return true
		}
	}
	return false
}

func validateTemplate(tpl, label string) error {
	tpl = strings.TrimSpace(tpl)
	if tpl == "" {
		return fmt.Errorf("%s不能为空", label)
	}
	if utf8.RuneCountInString(tpl) > 160 {
		return fmt.Errorf("%s过长（最多 160 字）", label)
	}
	if strings.ContainsAny(tpl, `/\`) || strings.Contains(tpl, "..") {
		return fmt.Errorf("%s无效，不能包含路径分隔符或连续两个点", label)
	}
	if !strings.Contains(tpl, "{name}") && !strings.Contains(tpl, "{original}") && !strings.Contains(tpl, "{pkg}") && !strings.Contains(tpl, "{id}") {
		return fmt.Errorf("%s至少要包含 {name}、{original}、{pkg} 或 {id} 之一，避免文件名重复", label)
	}
	return nil
}

// validateConfig 会就地规范化路径。
func validateConfig(cfg *Config, storage string) error {
	if cfg.Schema == 0 {
		cfg.Schema = configSchema
	}
	if cfg.Schema != configSchema {
		return fmt.Errorf("不支持的配置版本：%d", cfg.Schema)
	}
	if cfg.Conflict == "" {
		cfg.Conflict = conflictRename
	}
	if cfg.Excludes == nil {
		cfg.Excludes = []string{}
	}
	if cfg.Conflict != conflictRename && cfg.Conflict != conflictOverwrite && cfg.Conflict != conflictSkip {
		return fmt.Errorf("同名文件处理方式无效：%s", cfg.Conflict)
	}
	if cfg.IntervalSeconds < 3 || cfg.IntervalSeconds > 86400 {
		return errors.New("检查间隔必须在 3–86400 秒之间")
	}
	if cfg.SettleSeconds < 0 || cfg.SettleSeconds > 86400 {
		return errors.New("稳定后等待时间必须在 0–86400 秒之间（最长 24 小时）")
	}
	if math.IsNaN(cfg.MinSizeMB) || math.IsInf(cfg.MinSizeMB, 0) || cfg.MinSizeMB < 0 || cfg.MinSizeMB > 1048576 {
		return errors.New("最小文件大小必须在 0–1048576 MB 之间，0 表示不限制")
	}
	if math.IsNaN(cfg.MaxSizeMB) || math.IsInf(cfg.MaxSizeMB, 0) || cfg.MaxSizeMB < 0 || cfg.MaxSizeMB > 1048576 {
		return errors.New("最大文件大小必须在 0–1048576 MB 之间，0 表示不限制")
	}
	if cfg.MaxSizeMB > 0 && cfg.MaxSizeMB < cfg.MinSizeMB {
		return errors.New("最大文件大小不能小于最小文件大小")
	}
	src, err := normalizePath(cfg.Source, storage)
	if err != nil {
		return fmt.Errorf("源文件夹%v", err)
	}
	if insideSystemDir(src) {
		return fmt.Errorf("源文件夹不能是系统目录：%s", src)
	}
	cfg.Source = src
	if cfg.ApkEnabled {
		dst, err := normalizePath(cfg.ApkDest, storage)
		if err != nil {
			return fmt.Errorf("APK 目标文件夹%v", err)
		}
		if insideSystemDir(dst) {
			return fmt.Errorf("APK 目标文件夹不能是系统目录：%s", dst)
		}
		if dst == src {
			return errors.New("APK 目标文件夹不能与源文件夹相同")
		}
		if src == dst || strings.HasPrefix(src, dst+"/") {
			return errors.New("源文件夹不能位于 APK 目标文件夹内部")
		}
		if err := validateTemplate(cfg.ApkTemplate, "APK 命名模板"); err != nil {
			return err
		}
		cfg.ApkDest = dst
	}
	if cfg.ModuleEnabled {
		dst, err := normalizePath(cfg.ModuleDest, storage)
		if err != nil {
			return fmt.Errorf("模块目标文件夹%v", err)
		}
		if insideSystemDir(dst) {
			return fmt.Errorf("模块目标文件夹不能是系统目录：%s", dst)
		}
		if dst == src {
			return errors.New("模块目标文件夹不能与源文件夹相同")
		}
		if src == dst || strings.HasPrefix(src, dst+"/") {
			return errors.New("源文件夹不能位于模块目标文件夹内部")
		}
		if err := validateTemplate(cfg.ModuleTemplate, "模块命名模板"); err != nil {
			return err
		}
		cfg.ModuleDest = dst
	}
	seen := map[string]bool{}
	for i := range cfg.Categories {
		c := &cfg.Categories[i]
		def, ok := categoryByID(c.ID)
		if !ok {
			return fmt.Errorf("未知的文件分类：%s", c.ID)
		}
		if seen[c.ID] {
			return fmt.Errorf("文件分类重复：%s", c.ID)
		}
		seen[c.ID] = true
		if strings.TrimSpace(c.Template) == "" {
			c.Template = def.Template
		}
		// 只有启用的分类才校验目标，关闭的分类留着旧路径不影响保存。
		if !c.Enabled {
			continue
		}
		dst, err := normalizePath(c.Dest, storage)
		if err != nil {
			return fmt.Errorf("%s目标文件夹%v", def.Label, err)
		}
		if insideSystemDir(dst) {
			return fmt.Errorf("%s目标文件夹不能是系统目录：%s", def.Label, dst)
		}
		if dst == src {
			return fmt.Errorf("%s目标文件夹不能与源文件夹相同", def.Label)
		}
		if strings.HasPrefix(src, dst+"/") {
			return fmt.Errorf("源文件夹不能位于%s目标文件夹内部", def.Label)
		}
		if err := validateCategoryTemplate(c.Template, def.Label+"命名模板"); err != nil {
			return err
		}
		c.Dest = dst
	}
	for i := range cfg.Categories {
		switch cfg.Categories[i].DateFolders {
		case "", "year", "month":
		default:
			return fmt.Errorf("%s的日期子文件夹选项无效：%s", mustCategoryLabel(cfg.Categories[i].ID), cfg.Categories[i].DateFolders)
		}
	}
	excludes, err := normalizeExcludes(cfg.Excludes)
	if err != nil {
		return err
	}
	cfg.Excludes = excludes
	return nil
}

// normalizeExcludes 校验并整理排除规则：按文件名通配，最多 100 条，去重后保留原顺序。
func normalizeExcludes(list []string) ([]string, error) {
	out := make([]string, 0, len(list))
	seen := map[string]bool{}
	for _, raw := range list {
		pat := strings.TrimSpace(raw)
		if pat == "" {
			continue
		}
		if utf8.RuneCountInString(pat) > 64 {
			return nil, fmt.Errorf("排除规则过长（最多 64 字）：%s", pat)
		}
		if strings.ContainsAny(pat, `/\`) || strings.Contains(pat, "..") {
			return nil, fmt.Errorf("排除规则只能写文件名，不能包含路径：%s", pat)
		}
		if _, err := path.Match(strings.ToLower(pat), ""); err != nil {
			return nil, fmt.Errorf("排除规则格式错误：%s", pat)
		}
		key := strings.ToLower(pat)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, pat)
		if len(out) > 100 {
			return nil, errors.New("排除规则最多 100 条")
		}
	}
	return out, nil
}

func mustCategoryLabel(id string) string {
	if d, ok := categoryByID(id); ok {
		return d.Label
	}
	return id
}

// validateCategoryTemplate 针对图片/文档等分类：只有 {name}、{original} 能保证名字不重复。
func validateCategoryTemplate(tpl, label string) error {
	tpl = strings.TrimSpace(tpl)
	if tpl == "" {
		return fmt.Errorf("%s不能为空", label)
	}
	if utf8.RuneCountInString(tpl) > 160 {
		return fmt.Errorf("%s过长（最多 160 字）", label)
	}
	if strings.ContainsAny(tpl, `/\`) || strings.Contains(tpl, "..") {
		return fmt.Errorf("%s无效，不能包含路径分隔符或连续两个点", label)
	}
	if !strings.Contains(tpl, "{name}") && !strings.Contains(tpl, "{original}") {
		return fmt.Errorf("%s至少要包含 {name} 或 {original}，避免文件名重复", label)
	}
	return nil
}
