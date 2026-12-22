package main

import (
	"archive/zip"
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestRenderBase(t *testing.T) {
	cases := []struct {
		name string
		tpl  string
		m    Meta
		orig string
		ext  string
		want string
	}{
		{"默认模板", "{name}_v{version}", Meta{Name: "质感文件", Version: "1.7.5"}, "MaterialFiles", ".apk", "质感文件_v1.7.5"},
		{"版本为空去掉装饰", "{name}_v{version}", Meta{Name: "应用", Version: ""}, "app", ".apk", "应用"},
		{"版本为空连字符", "{name}-{version}", Meta{Name: "应用", Version: "  "}, "app", ".apk", "应用"},
		{"版本为空空格v", "{name} v{version}", Meta{Name: "应用", Version: ""}, "app", ".apk", "应用"},
		{"版本在前", "{version}_{name}", Meta{Name: "应用", Version: "3.1"}, "app", ".apk", "3.1_应用"},
		{"版本在前为空", "{version}_{name}", Meta{Name: "应用", Version: ""}, "app", ".apk", "应用"},
		{"括号版本为空", "{name} ({version})", Meta{Name: "应用", Version: ""}, "app", ".apk", "应用"},
		{"方括号版本为空", "[{version}] {name}", Meta{Name: "应用", Version: ""}, "app", ".apk", "应用"},
		{"括号版本有值", "{name} ({version})", Meta{Name: "应用", Version: "1.0"}, "app", ".apk", "应用 (1.0)"},
		{"名字自带_v版本正常", "{name}", Meta{Name: "工具_v", Version: "2.0"}, "x", ".apk", "工具_v"},
		{"名字自带_v版本为空默认模板", "{name}_v{version}", Meta{Name: "工具_v", Version: ""}, "x", ".apk", "工具_v"},
		{"名字自带_v版本为空单变量", "{name}", Meta{Name: "工具_v", Version: ""}, "x", ".apk", "工具_v"},
		{"名字结尾v无分隔符", "{name}v{version}", Meta{Name: "App", Version: ""}, "x", ".apk", "Appv"},
		{"非法字符", `{name}`, Meta{Name: `A/B:C*D?E"F<G>H|I`, Version: ""}, "x", ".apk", "A_B_C_D_E_F_G_H_I"},
		{"版本非法字符", "{name}_v{version}", Meta{Name: "应用", Version: "1.0/beta"}, "x", ".apk", "应用_v1.0_beta"},
		{"多余空白折叠", "{name}", Meta{Name: "My   App\n\tPro", Version: ""}, "x", ".apk", "My App Pro"},
		{"结尾点清理", "{name}", Meta{Name: "App...", Version: ""}, "x", ".apk", "App"},
		{"名字为空回退原名", "{name}", Meta{Name: "", Version: ""}, "orig.name", ".apk", "orig.name"},
		{"全部变量", "{original}_{code}_{pkg}_{id}_{author}", Meta{Name: "n", Code: "42", Package: "com.x", Author: "me"}, "orig", ".zip", "orig_42_com.x_com.x_me"},
		{"默认模块模板", "{name}_{version}", Meta{Name: "Sortify", Version: "5.0"}, "sortify", ".zip", "Sortify_5.0"},
		{"名字自带_v版本为空默认模板2", "{name}_{version}", Meta{Name: "工具_v", Version: ""}, "x", ".zip", "工具_v"},
		{"中段占位符版本为空保留连接", "{name}_{version}_signed", Meta{Name: "应用", Version: ""}, "x", ".apk", "应用_signed"},
		{"中段占位符版本有值", "{name}_{version}_signed", Meta{Name: "应用", Version: "1.0"}, "x", ".apk", "应用_1.0_signed"},
		{"占位符在最前中段", "{version}_{name}_debug", Meta{Name: "应用", Version: ""}, "x", ".apk", "应用_debug"},
		{"括号前后有内容", "({version}) {name}", Meta{Name: "应用", Version: ""}, "x", ".apk", "应用"},
		{"控制字符", "{name}", Meta{Name: "A\x01B\x7fC", Version: ""}, "x", ".apk", "A_B_C"},
	}
	for _, c := range cases {
		got := renderBase(c.tpl, c.m, c.orig, c.ext)
		if got != c.want {
			t.Errorf("%s: renderBase = %q, want %q", c.name, got, c.want)
		}
	}
}

func TestRenderBaseTruncate(t *testing.T) {
	base := renderBase("{name}", Meta{Name: strings.Repeat("测", 120)}, "x", ".apk")
	if n := utf8.RuneCountInString(base); n > maxBaseRunes {
		t.Errorf("中文长名超过 %d 字符：%d", maxBaseRunes, n)
	}
	if len(base)+len(".apk") > maxNameBytes {
		t.Errorf("中文长名字节数超过 %d：%d", maxNameBytes, len(base)+len(".apk"))
	}
	if base == "" || strings.HasSuffix(base, "_") || strings.HasSuffix(base, " ") {
		t.Errorf("截断结果异常：%q", base)
	}
	ascii := renderBase("{name}_v{version}", Meta{Name: strings.Repeat("a", 200), Version: "1.0"}, "x", ".apk")
	if utf8.RuneCountInString(ascii) > maxBaseRunes {
		t.Errorf("英文长名未截断：%d", utf8.RuneCountInString(ascii))
	}
	// 89 个汉字(267 字节) + 后缀，按字节截断也必须合法
	mix := renderBase("{name}_v{version}", Meta{Name: strings.Repeat("测", 89), Version: "1"}, "x", ".apk")
	if len(mix)+len(".apk") > maxNameBytes {
		t.Errorf("混合长名字节数超限：%d", len(mix)+len(".apk"))
	}
	short := renderBase("{name}", Meta{Name: "短名", Version: ""}, "x", ".apk")
	if short != "短名" {
		t.Errorf("短名被误改：%q", short)
	}
}

func TestIsTempOrHidden(t *testing.T) {
	hidden := []string{"", ".hidden", ".a.apk", "a.tmp", "a.temp", "a~", "x.apk.crdownload", "x.apk.part", "x.APK.PART", "a.aria2", "a.!qb", "a.bc!", "a.downloading"}
	for _, n := range hidden {
		if !isTempOrHidden(n) {
			t.Errorf("isTempOrHidden(%q) = false, want true", n)
		}
	}
	normal := []string{"app.apk", "APP.APK", "mod.zip", "a.b.apk", "v1.2~beta.apk"}
	for _, n := range normal {
		if isTempOrHidden(n) {
			t.Errorf("isTempOrHidden(%q) = true, want false", n)
		}
	}
}

func baseCfg(storage string) Config { return defaultConfig(storage) }

func TestValidateConfig(t *testing.T) {
	storage := "/sdcard"
	ok := func(name string, mut func(c *Config)) {
		t.Helper()
		c := baseCfg(storage)
		mut(&c)
		if err := validateConfig(&c, storage); err != nil {
			t.Errorf("%s: 预期通过，实际报错：%v", name, err)
		}
	}
	bad := func(name string, mut func(c *Config)) {
		t.Helper()
		c := baseCfg(storage)
		mut(&c)
		if err := validateConfig(&c, storage); err == nil {
			t.Errorf("%s: 预期报错，实际通过", name)
		}
	}

	ok("默认配置", func(c *Config) {})
	ok("路径规范化", func(c *Config) { c.Source = "/sdcard//Download/"; c.ApkDest = "/storage/emulated/0/Download/APK" })
	ok("目标在源内部", func(c *Config) { c.Source = "/sdcard/Download"; c.ApkDest = "/sdcard/Download/APK" })
	ok("两个目标相同", func(c *Config) { c.ModuleDest = c.ApkDest })
	ok("关闭 APK 时不校验其路径", func(c *Config) { c.ApkEnabled = false; c.ApkDest = "" })
	ok("schema 缺省补当前版本", func(c *Config) { c.Schema = 0 })
	ok("同名处理加编号", func(c *Config) { c.Conflict = conflictRename })
	ok("同名处理覆盖", func(c *Config) { c.Conflict = conflictOverwrite })
	ok("同名处理跳过", func(c *Config) { c.Conflict = conflictSkip })
	ok("开启图片分类", func(c *Config) { c.Categories[0].Enabled = true })
	ok("开启其他文件分类", func(c *Config) { c.Categories[5].Enabled = true; c.Categories[5].Dest = "/sdcard/Download/其他" })
	ok("等待 0 秒", func(c *Config) { c.SettleSeconds = 0 })
	ok("等待 24 小时", func(c *Config) { c.SettleSeconds = 86400 })
	ok("间隔 3 秒", func(c *Config) { c.IntervalSeconds = 3 })
	ok("间隔 24 小时", func(c *Config) { c.IntervalSeconds = 86400 })
	ok("模板用 original", func(c *Config) { c.ApkTemplate = "{original}" })
	ok("模板用 pkg", func(c *Config) { c.ApkTemplate = "{pkg}_{version}" })
	ok("模板用 id", func(c *Config) { c.ModuleTemplate = "{id} {version}" })

	bad("相对路径", func(c *Config) { c.Source = "Download" })
	bad("空路径", func(c *Config) { c.Source = "  " })
	bad("点点路径", func(c *Config) { c.Source = "/sdcard/Download/../Android" })
	bad("单点路径", func(c *Config) { c.Source = "/sdcard/./Download" })
	bad("根目录", func(c *Config) { c.Source = "/" })
	bad("系统目录 system", func(c *Config) { c.ApkDest = "/system/app" })
	bad("系统目录 data", func(c *Config) { c.ModuleDest = "/data/local/tmp" })
	bad("系统目录 proc", func(c *Config) { c.Source = "/proc" })
	bad("源等于 APK 目标", func(c *Config) { c.ApkDest = c.Source })
	bad("源等于模块目标", func(c *Config) { c.ModuleDest = c.Source })
	bad("源在 APK 目标内部", func(c *Config) { c.Source = "/sdcard/A/B"; c.ApkDest = "/sdcard/A" })
	bad("源在模块目标内部", func(c *Config) { c.Source = "/sdcard/A/B"; c.ModuleDest = "/sdcard/A" })
	bad("间隔太小", func(c *Config) { c.IntervalSeconds = 2 })
	bad("间隔太大", func(c *Config) { c.IntervalSeconds = 86401 })
	bad("等待负数", func(c *Config) { c.SettleSeconds = -1 })
	bad("等待超限", func(c *Config) { c.SettleSeconds = 86401 })
	bad("模板为空", func(c *Config) { c.ApkTemplate = " " })
	bad("模板过长", func(c *Config) { c.ModuleTemplate = "{name}" + strings.Repeat("x", 161) })
	bad("模板含斜杠", func(c *Config) { c.ApkTemplate = "{name}/x" })
	bad("模板含反斜杠", func(c *Config) { c.ModuleTemplate = "{name}\\x" })
	bad("模板含点点", func(c *Config) { c.ApkTemplate = "{name}..x" })
	bad("模板没有稳定变量", func(c *Config) { c.ApkTemplate = "{version}" })
	bad("不支持的 schema", func(c *Config) { c.Schema = 4 })
	bad("同名处理非法", func(c *Config) { c.Conflict = "delete" })
	bad("分类目标等于源", func(c *Config) { c.Categories[0].Enabled = true; c.Categories[0].Dest = c.Source })
	bad("分类目标在系统目录", func(c *Config) { c.Categories[1].Enabled = true; c.Categories[1].Dest = "/system/media" })
	bad("分类模板无稳定变量", func(c *Config) { c.Categories[3].Enabled = true; c.Categories[3].Template = "{date}" })
	bad("未知分类", func(c *Config) { c.Categories = append(c.Categories, CategoryConfig{ID: "music2"}) })

	c := baseCfg(storage)
	c.Source = "/sdcard//Download/"
	c.ApkDest = "/storage/emulated/0/Download/APK"
	if err := validateConfig(&c, storage); err != nil {
		t.Fatal(err)
	}
	if c.Source != "/sdcard/Download" || c.ApkDest != "/sdcard/Download/APK" {
		t.Errorf("路径未规范化：source=%q apkDest=%q", c.Source, c.ApkDest)
	}

	// 非 /sdcard 存储根（测试环境）不做别名替换
	c2 := baseCfg("/tmp/sd")
	c2.Source = "/storage/emulated/0/Download"
	if err := validateConfig(&c2, "/tmp/sd"); err != nil {
		t.Errorf("非 /sdcard 存储根不应报错：%v", err)
	}
	if c2.Source != "/storage/emulated/0/Download" {
		t.Errorf("非 /sdcard 存储根不应替换别名：%q", c2.Source)
	}
}

func TestLoadConfigDefaultsAndCorrupt(t *testing.T) {
	dir := t.TempDir()
	cfg, err := loadConfig(dir, "/sdcard")
	if err != nil {
		t.Fatalf("缺省配置报错：%v", err)
	}
	if cfg.Source != "/sdcard/Download" || cfg.ApkDest != "/sdcard/Download/APK" || !cfg.AutoSort || cfg.SettleSeconds != 3 || cfg.IntervalSeconds != 10 {
		t.Errorf("默认配置不符：%+v", cfg)
	}
	// 只写部分字段时其余保留默认值
	if err := os.WriteFile(configPath(dir), []byte(`{"autoSort":false,"settleSeconds":60}`), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err = loadConfig(dir, "/sdcard")
	if err != nil {
		t.Fatalf("部分字段配置报错：%v", err)
	}
	if cfg.AutoSort || cfg.SettleSeconds != 60 || cfg.IntervalSeconds != 10 || cfg.Source != "/sdcard/Download" {
		t.Errorf("部分字段合并结果不符：%+v", cfg)
	}
	// 损坏的 JSON
	os.WriteFile(configPath(dir), []byte(`{bad`), 0o600)
	if _, err := loadConfig(dir, "/sdcard"); err == nil {
		t.Error("损坏的 JSON 应报错")
	}
	// 非法取值
	os.WriteFile(configPath(dir), []byte(`{"intervalSeconds":1}`), 0o600)
	if _, err := loadConfig(dir, "/sdcard"); err == nil {
		t.Error("非法 intervalSeconds 应报错")
	}
}

func writeZip(t *testing.T, path string, files map[string]string) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	for name, body := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	f.Close()
}

func TestParseModuleZip(t *testing.T) {
	dir := t.TempDir()
	valid := "id=apksort\r\nname=APK 与模块自动整理\nversion=1.2\nversionCode=3\nauthor=豆包\n# 注释\nunknown=x\n"
	p := filepath.Join(dir, "mod.zip")
	writeZip(t, p, map[string]string{"META-INF/x": "1", "module.prop": valid, "service.sh": "#!/system/bin/sh"})
	info, err := parseModuleZip(p)
	if err != nil || info == nil {
		t.Fatalf("正常模块解析失败：info=%v err=%v", info, err)
	}
	if info.ID != "apksort" || info.Name != "APK 与模块自动整理" || info.Version != "1.2" || info.VersionCode != "3" || info.Author != "豆包" {
		t.Errorf("解析结果不符：%+v", info)
	}

	// 带 BOM 且 name 缺失时回退为 id
	p = filepath.Join(dir, "bom.zip")
	writeZip(t, p, map[string]string{"module.prop": "\uFEFFid=onlyid\nversion=1\n"})
	info, err = parseModuleZip(p)
	if err != nil || info == nil || info.Name != "onlyid" {
		t.Errorf("BOM/回退 id 失败：info=%+v err=%v", info, err)
	}

	// 普通 zip（module.prop 在子目录）应忽略
	p = filepath.Join(dir, "plain.zip")
	writeZip(t, p, map[string]string{"sub/module.prop": valid, "readme.txt": "hi"})
	if info, err = parseModuleZip(p); info != nil || err != nil {
		t.Errorf("子目录 module.prop 不应视为模块：info=%+v err=%v", info, err)
	}

	// module.prop 只有注释 → 内容为空报错
	p = filepath.Join(dir, "emptyprop.zip")
	writeZip(t, p, map[string]string{"module.prop": "# nothing\n\n"})
	if _, err = parseModuleZip(p); err == nil {
		t.Error("空 module.prop 应报错")
	}

	// 有 module.prop 但 name/id 都没有 → 缺少模块名称
	p = filepath.Join(dir, "noname.zip")
	writeZip(t, p, map[string]string{"module.prop": "description=abc\n"})
	if _, err = parseModuleZip(p); err == nil {
		t.Error("缺少名称应报错")
	}

	// 有 name 无 id 也能解析
	p = filepath.Join(dir, "nameonly.zip")
	writeZip(t, p, map[string]string{"module.prop": "name=只有名字\nversion=2.0\n"})
	info, err = parseModuleZip(p)
	if err != nil || info == nil || info.ID != "" || info.Name != "只有名字" || info.Version != "2.0" {
		t.Errorf("仅有 name 解析异常：info=%+v err=%v", info, err)
	}

	// 不是 zip
	p = filepath.Join(dir, "bad.zip")
	os.WriteFile(p, []byte("not a zip"), 0o644)
	if _, err = parseModuleZip(p); err == nil {
		t.Error("非 zip 文件应报错")
	}

	// 带反斜杠路径的 module.prop 也能识别
	p = filepath.Join(dir, "backslash.zip")
	writeZip(t, p, map[string]string{`.\module.prop`: valid})
	if info, err = parseModuleZip(p); err != nil || info == nil {
		t.Errorf("反斜杠路径 module.prop 未识别：info=%+v err=%v", info, err)
	}
}

func TestPlaceFileAndDedupe(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "src")
	dest := filepath.Join(dir, "dest", "nested") // 目标目录不存在时自动创建
	os.MkdirAll(src, 0o755)
	write := func(path, body string) {
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(src, "a.apk"), "content-1")
	old := time.Now().Add(-time.Hour)
	os.Chtimes(filepath.Join(src, "a.apk"), old, old)

	dst, action, _, err := placeFile(filepath.Join(src, "a.apk"), dest, "应用_v1.0", ".apk", false, conflictRename)
	if err != nil || action != "moved" || filepath.Base(dst) != "应用_v1.0.apk" {
		t.Fatalf("首次移动失败：dst=%q action=%q err=%v", dst, action, err)
	}
	if fileExists(filepath.Join(src, "a.apk")) {
		t.Error("移动后源文件应不存在")
	}
	if fi, _ := os.Stat(dst); fi == nil || fi.ModTime().Unix() != old.Unix() {
		t.Error("移动后修改时间应保留")
	}

	// 同名不同内容 → (2)
	write(filepath.Join(src, "a.apk"), "content-2")
	dst2, action2, _, err := placeFile(filepath.Join(src, "a.apk"), dest, "应用_v1.0", ".apk", false, conflictRename)
	if err != nil || action2 != "moved" || filepath.Base(dst2) != "应用_v1.0 (2).apk" {
		t.Errorf("冲突编号失败：dst=%q action=%q err=%v", dst2, action2, err)
	}

	// 同名同内容 dedupe=false → 仍然 (3)，源保留到目标
	write(filepath.Join(src, "a.apk"), "content-1")
	dst3, action3, _, err := placeFile(filepath.Join(src, "a.apk"), dest, "应用_v1.0", ".apk", false, conflictRename)
	if err != nil || action3 != "moved" || filepath.Base(dst3) != "应用_v1.0 (3).apk" {
		t.Errorf("关闭去重冲突编号失败：dst=%q action=%q err=%v", dst3, action3, err)
	}

	// 同名同内容 dedupe=true → 删源，目标不变
	write(filepath.Join(src, "a.apk"), "content-1")
	dst4, action4, _, err := placeFile(filepath.Join(src, "a.apk"), dest, "应用_v1.0", ".apk", true, conflictRename)
	if err != nil || action4 != "dedupe" || dst4 != dst {
		t.Errorf("去重失败：dst=%q action=%q err=%v", dst4, action4, err)
	}
	if fileExists(filepath.Join(src, "a.apk")) {
		t.Error("去重后源文件应被删除")
	}
	// 同名同内容但首次出现就 dedupe=true
	write(filepath.Join(src, "b.apk"), "content-1")
	b2, act, _, err := placeFile(filepath.Join(src, "b.apk"), dest, "其他名", ".apk", true, conflictRename)
	if err != nil || act != "moved" || filepath.Base(b2) != "其他名.apk" {
		t.Errorf("dedupe=true 无冲突应正常移动：%q %q %v", b2, act, err)
	}
	write(filepath.Join(src, "b.apk"), "content-1")
	b3, act3, _, err := placeFile(filepath.Join(src, "b.apk"), dest, "其他名", ".apk", true, conflictRename)
	if err != nil || act3 != "dedupe" || b3 != b2 || fileExists(filepath.Join(src, "b.apk")) {
		t.Errorf("dedupe=true 第二次应去重：%q %q %v", b3, act3, err)
	}

	// 目标同名位置是文件夹 → 跳过到下一个序号
	write(filepath.Join(src, "c.apk"), "content-c")
	os.MkdirAll(filepath.Join(dest, "目录_v1.apk"), 0o755)
	cDst, cAct, _, err := placeFile(filepath.Join(src, "c.apk"), dest, "目录_v1", ".apk", false, conflictRename)
	if err != nil || cAct != "moved" || filepath.Base(cDst) != "目录_v1 (2).apk" {
		t.Errorf("同名文件夹冲突处理失败：%q %q %v", cDst, cAct, err)
	}

	// 空文件去重也要正确
	write(filepath.Join(src, "e1.apk"), "")
	write(filepath.Join(src, "e2.apk"), "")
	e1, _, _, _ := placeFile(filepath.Join(src, "e1.apk"), dest, "空", ".apk", true, conflictRename)
	_, actE, _, err := placeFile(filepath.Join(src, "e2.apk"), dest, "空", ".apk", true, conflictRename)
	if err != nil || actE != "dedupe" || fileExists(filepath.Join(src, "e2.apk")) || !fileExists(e1) {
		t.Errorf("空文件去重失败：act=%q err=%v", actE, err)
	}
}

func TestSameContent(t *testing.T) {
	dir := t.TempDir()
	a := filepath.Join(dir, "a")
	b := filepath.Join(dir, "b")
	os.WriteFile(a, []byte("same"), 0o644)
	os.WriteFile(b, []byte("same"), 0o644)
	if !sameContent(a, b) {
		t.Error("相同内容应返回 true")
	}
	os.WriteFile(b, []byte("diff"), 0o644)
	if sameContent(a, b) {
		t.Error("不同内容应返回 false")
	}
	if sameContent(a, filepath.Join(dir, "missing")) {
		t.Error("文件不存在应返回 false")
	}
	if sameContent(filepath.Join(dir, "missing"), filepath.Join(dir, "missing2")) {
		t.Error("两个都不存在不能算相同")
	}
	// 目录不能算普通文件
	if sameContent(dir, dir) {
		t.Error("目录不应算相同内容文件")
	}
}

func TestPreviewDestReserved(t *testing.T) {
	dir := t.TempDir()
	src1 := filepath.Join(dir, "a.apk")
	src2 := filepath.Join(dir, "b.apk")
	os.WriteFile(src1, []byte("same"), 0o644)
	os.WriteFile(src2, []byte("same"), 0o644)
	reserved := map[string]string{}
	d1, st1, _, _ := previewDest(dir, "X", ".apk", src1, false, conflictRename, reserved)
	if st1 != "move" || filepath.Base(d1) != "X.apk" {
		t.Fatalf("first: %s %s", d1, st1)
	}
	reserved[d1] = src1
	d2, st2, _, _ := previewDest(dir, "X", ".apk", src2, false, conflictRename, reserved)
	if st2 != "move" || filepath.Base(d2) != "X (2).apk" {
		t.Fatalf("second: %s %s", d2, st2)
	}
	// 开启去重时，第二个同内容文件应预览为与第一个去重
	d3, st3, _, _ := previewDest(dir, "X", ".apk", src2, true, conflictRename, reserved)
	if st3 != "dedupe" || d3 != d1 {
		t.Fatalf("dedupe: %s %s", d3, st3)
	}
}

func TestPreviewDest(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "s.apk")
	dest := filepath.Join(dir, "dest")
	os.MkdirAll(dest, 0o755)
	os.WriteFile(src, []byte("abc"), 0o644)

	d, st, _, _ := previewDest(dest, "X_v1", ".apk", src, false, conflictRename, nil)
	if st != "move" || filepath.Base(d) != "X_v1.apk" {
		t.Errorf("空目录预览异常：%q %q", d, st)
	}
	os.WriteFile(filepath.Join(dest, "X_v1.apk"), []byte("abc"), 0o644)
	d, st, _, _ = previewDest(dest, "X_v1", ".apk", src, false, conflictRename, nil)
	if st != "move" || filepath.Base(d) != "X_v1 (2).apk" {
		t.Errorf("冲突预览异常：%q %q", d, st)
	}
	d, st, _, _ = previewDest(dest, "X_v1", ".apk", src, true, conflictRename, nil)
	if st != "dedupe" || filepath.Base(d) != "X_v1.apk" {
		t.Errorf("去重预览异常：%q %q", d, st)
	}
	os.WriteFile(filepath.Join(dest, "X_v1.apk"), []byte("zzz"), 0o644)
	_, st, _, _ = previewDest(dest, "X_v1", ".apk", src, true, conflictRename, nil)
	if st != "move" {
		t.Errorf("内容不同不应预览为去重：%q", st)
	}
}

func TestStabilityTracker(t *testing.T) {
	tr := newStabilityTracker()
	base := time.Now()
	fi := func(size int64, mtime time.Time) os.FileInfo {
		return fakeFileInfo{size: size, mtime: mtime}
	}
	settle := 3 * time.Second
	oldFile := fi(10, base.Add(-10*time.Second))
	if tr.stable("a.apk", oldFile, base, settle) {
		t.Error("首次看到文件不应立即稳定")
	}
	if tr.stable("a.apk", oldFile, base.Add(2*time.Second), settle) {
		t.Error("2 秒时还不够 3 秒稳定期")
	}
	if !tr.stable("a.apk", oldFile, base.Add(3*time.Second), settle) {
		t.Error("3 秒且 mtime 足够旧应稳定")
	}
	if tr.stable("a.apk", fi(11, base.Add(-10*time.Second)), base.Add(4*time.Second), settle) {
		t.Error("大小变化应重新计时")
	}
	if !tr.stable("a.apk", fi(11, base.Add(-10*time.Second)), base.Add(7*time.Second), settle) {
		t.Error("变化后再等 3 秒应稳定")
	}
	if tr.stable("b.apk", fi(10, base), base, settle) {
		t.Error("刚写入的文件首次看到不应稳定")
	}
	if tr.stable("b.apk", fi(10, base), base.Add(2*time.Second), settle) {
		t.Error("mtime 只过了 2 秒不应稳定")
	}
	if !tr.stable("b.apk", fi(10, base), base.Add(3*time.Second), settle) {
		t.Error("mtime 过 3 秒且观察够久应稳定")
	}
	// settle=0 立即稳定
	if !tr.stable("c.apk", fi(1, base), base, 0) {
		t.Error("settle=0 应立即返回稳定")
	}
	tr.prune(map[string]bool{"a.apk": true})
	if _, ok := tr.seen["b.apk"]; ok {
		t.Error("prune 未清理不存在的文件")
	}
	if _, ok := tr.seen["a.apk"]; !ok {
		t.Error("prune 误删存在的文件")
	}
	// 未来时间（时钟回拨）不应稳定
	if tr.stable("d.apk", fi(1, base.Add(time.Hour)), base, settle) {
		t.Error("mtime 在未来不应判稳定")
	}
}

type fakeFileInfo struct {
	size  int64
	mtime time.Time
}

func (f fakeFileInfo) Name() string       { return "fake" }
func (f fakeFileInfo) Size() int64        { return f.size }
func (f fakeFileInfo) Mode() os.FileMode  { return 0o644 }
func (f fakeFileInfo) ModTime() time.Time { return f.mtime }
func (f fakeFileInfo) IsDir() bool        { return false }
func (f fakeFileInfo) Sys() any           { return nil }

func TestHolds(t *testing.T) {
	state := t.TempDir()
	if holds := loadHolds(state); len(holds) != 0 {
		t.Errorf("无文件时应为空：%v", holds)
	}
	os.WriteFile(holdsPath(state), []byte("bad json"), 0o600)
	if holds := loadHolds(state); len(holds) != 0 {
		t.Error("只读兼容接口对损坏文件返回空列表")
	}
	if _, err := readHolds(state); err == nil {
		t.Error("会改文件的接口必须报告损坏的 holds.json，不能当成无保护")
	}
	os.Remove(holdsPath(state))

	src := t.TempDir()
	a := filepath.Join(src, "a.apk")
	b := filepath.Join(src, "b.zip")
	os.WriteFile(a, []byte("aaa"), 0o644)
	os.WriteFile(b, []byte("bbbb"), 0o644)
	if err := addHold(state, a); err != nil {
		t.Fatal(err)
	}
	// 重复添加更新而不是新增
	os.WriteFile(a, []byte("aaaaa"), 0o644)
	if err := addHold(state, a); err != nil {
		t.Fatal(err)
	}
	if err := addHold(state, b); err != nil {
		t.Fatal(err)
	}
	if err := addHold(state, filepath.Join(src, "missing")); err == nil {
		t.Error("不存在的文件 addHold 应报错")
	}
	holds := loadHolds(state)
	if len(holds) != 2 || holds[0].Size != 5 {
		t.Errorf("holds 内容不符：%+v", holds)
	}
	// 空路径且非全部放行 → 报错，不能误清空
	if _, err := releaseHolds(state, "", false); err == nil {
		t.Error("空路径 releaseHolds 应报错")
	}
	if len(loadHolds(state)) != 2 {
		t.Error("空路径放行不应改动 holds")
	}
	left, err := releaseHolds(state, a, false)
	if err != nil || len(left) != 1 || left[0].Path != b {
		t.Errorf("单个放行异常：%+v err=%v", left, err)
	}
	left, err = releaseHolds(state, "", true)
	if err != nil || len(left) != 0 || len(loadHolds(state)) != 0 {
		t.Errorf("全部放行异常：%+v err=%v", left, err)
	}
}

func TestUndoFlow(t *testing.T) {
	root := t.TempDir()
	state := filepath.Join(root, "state")
	os.MkdirAll(state, 0o700)
	src := filepath.Join(root, "Download")
	dest := filepath.Join(root, "APK")
	os.MkdirAll(src, 0o755)

	// --- 正常撤销 + 撤销保护 ---
	os.WriteFile(filepath.Join(src, "a.apk"), []byte("data-a"), 0o644)
	dst, _, _, err := placeFile(filepath.Join(src, "a.apk"), dest, "A_v1", ".apk", false, conflictRename)
	if err != nil {
		t.Fatal(err)
	}
	item := Item{Source: filepath.Join(src, "a.apk"), FileName: "a.apk", Type: "apk", Status: "moved", Dest: dst}
	sum := Summary{Candidates: 1, Moved: 1}
	if ok, err := recordRun(state, "manual", []Item{item}, sum, 100, 200); err != nil || !ok {
		t.Fatalf("recordRun 失败：%v %v", ok, err)
	}
	res, err := undoLast(state)
	if err != nil || res.Restored != 1 || res.RunID == "" {
		t.Fatalf("撤销失败：%+v err=%v", res, err)
	}
	if !fileExists(filepath.Join(src, "a.apk")) || fileExists(dst) {
		t.Error("撤销后文件应回到源路径且目标不存在")
	}
	holds := loadHolds(state)
	if len(holds) != 1 || holds[0].Path != filepath.Join(src, "a.apk") {
		t.Errorf("撤销后应写入 hold：%+v", holds)
	}
	fi, _ := os.Stat(filepath.Join(src, "a.apk"))
	if holds[0].Size != fi.Size() || holds[0].Mtime != fi.ModTime().UnixNano() {
		t.Error("hold 的大小/mtime 应与恢复后的文件一致")
	}
	h := loadHistory(state)
	if !h.Runs[0].Undone || h.Runs[0].UndoRestored != 1 || h.Runs[0].Items[0].Status != "undone" {
		t.Errorf("撤销后历史状态不符：%+v", h.Runs[0])
	}
	if _, err := undoLast(state); err == nil {
		t.Error("重复撤销应报错")
	}

	// --- 部分冲突：恢复能恢复的，保留剩余文件供下次继续撤销 ---
	root2 := t.TempDir()
	state2 := filepath.Join(root2, "state")
	os.MkdirAll(state2, 0o700)
	src2 := filepath.Join(root2, "Download")
	dest2 := filepath.Join(root2, "APK")
	os.MkdirAll(src2, 0o755)
	os.WriteFile(filepath.Join(src2, "a.apk"), []byte("aa"), 0o644)
	os.WriteFile(filepath.Join(src2, "b.apk"), []byte("bb"), 0o644)
	da, _, _, _ := placeFile(filepath.Join(src2, "a.apk"), dest2, "A", ".apk", false, conflictRename)
	db, _, _, _ := placeFile(filepath.Join(src2, "b.apk"), dest2, "B", ".apk", false, conflictRename)
	items := []Item{
		{Source: filepath.Join(src2, "a.apk"), FileName: "a.apk", Status: "moved", Dest: da},
		{Source: filepath.Join(src2, "b.apk"), FileName: "b.apk", Status: "moved", Dest: db},
	}
	recordRun(state2, "manual", items, Summary{Candidates: 2, Moved: 2}, 1, 2)
	os.WriteFile(filepath.Join(src2, "b.apk"), []byte("new-download"), 0o644) // 原位置被占 → 冲突
	res, err = undoLast(state2)
	if err != nil {
		t.Fatalf("部分冲突撤销不应报错：%v", err)
	}
	if res.Restored != 1 || res.Conflicted != 1 || res.Failed != 0 {
		t.Errorf("部分冲突计数不符：%+v", res)
	}
	if !fileExists(filepath.Join(src2, "a.apk")) || !fileExists(db) {
		t.Error("A 应恢复、B 应留在目标")
	}
	if len(loadHolds(state2)) != 1 || loadHolds(state2)[0].Path != filepath.Join(src2, "a.apk") {
		t.Error("只有恢复成功的文件才应有 hold")
	}
	h2 := loadHistory(state2).Runs[0]
	if h2.Undone || h2.UndoRestored != 1 || h2.UndoRemaining != 1 {
		t.Errorf("部分恢复后应保留剩余撤销进度：%+v", h2)
	}
	// 排除 B 的冲突后再次撤销，应继续同一批而不是报“没有记录”。
	os.Remove(filepath.Join(src2, "b.apk"))
	res, err = undoLast(state2)
	if err != nil || res.Restored != 1 || res.Conflicted != 0 {
		t.Fatalf("部分撤销后应能继续撤销剩余文件：%+v err=%v", res, err)
	}
	h2 = loadHistory(state2).Runs[0]
	if !h2.Undone || h2.UndoRestored != 2 || h2.UndoRemaining != 0 || !fileExists(filepath.Join(src2, "b.apk")) {
		t.Errorf("继续撤销后应全部完成：%+v", h2)
	}

	// --- 全部冲突：不标已撤销，允许重试 ---
	root3 := t.TempDir()
	state3 := filepath.Join(root3, "state")
	os.MkdirAll(state3, 0o700)
	src3 := filepath.Join(root3, "Download")
	dest3 := filepath.Join(root3, "APK")
	os.MkdirAll(src3, 0o755)
	os.WriteFile(filepath.Join(src3, "a.apk"), []byte("aa"), 0o644)
	da, _, _, _ = placeFile(filepath.Join(src3, "a.apk"), dest3, "A", ".apk", false, conflictRename)
	items = []Item{{Source: filepath.Join(src3, "a.apk"), FileName: "a.apk", Status: "moved", Dest: da}}
	recordRun(state3, "manual", items, Summary{Candidates: 1, Moved: 1}, 1, 2)
	// 冲突1：源位置被占
	os.WriteFile(filepath.Join(src3, "a.apk"), []byte("blocker"), 0o644)
	res, err = undoLast(state3)
	if err == nil || res.Restored != 0 || res.Conflicted != 1 || res.RunID == "" {
		t.Errorf("全部冲突应返回错误且保留 RunID：%+v err=%v", res, err)
	}
	if loadHistory(state3).Runs[0].Undone {
		t.Error("一个都没恢复时不应标记已撤销")
	}
	// 排除冲突后重试成功
	os.Remove(filepath.Join(src3, "a.apk"))
	res, err = undoLast(state3)
	if err != nil || res.Restored != 1 || !loadHistory(state3).Runs[0].Undone {
		t.Errorf("重试撤销应成功：%+v err=%v", res, err)
	}

	// --- 目标被替换成同名文件夹：算冲突，不能把文件夹搬回下载目录 ---
	root4 := t.TempDir()
	state4 := filepath.Join(root4, "state")
	os.MkdirAll(state4, 0o700)
	src4 := filepath.Join(root4, "Download")
	dest4 := filepath.Join(root4, "APK")
	os.MkdirAll(src4, 0o755)
	os.WriteFile(filepath.Join(src4, "a.apk"), []byte("aa"), 0o644)
	da, _, _, _ = placeFile(filepath.Join(src4, "a.apk"), dest4, "A", ".apk", false, conflictRename)
	recordRun(state4, "manual", []Item{{Source: filepath.Join(src4, "a.apk"), FileName: "a.apk", Status: "moved", Dest: da}}, Summary{Candidates: 1, Moved: 1}, 1, 2)
	os.Remove(da)
	os.MkdirAll(da, 0o755)
	if res, err = undoLast(state4); err == nil || res.Conflicted != 1 {
		t.Errorf("目标被替换成文件夹应算冲突：%+v err=%v", res, err)
	}
	if fileExists(filepath.Join(src4, "a.apk")) || !fileExists(da) {
		t.Error("不应把文件夹搬回下载目录")
	}
}

func TestUndoIgnoresDedupeItems(t *testing.T) {
	state := t.TempDir()
	root := t.TempDir()
	src := filepath.Join(root, "Download")
	dest := filepath.Join(root, "APK")
	os.MkdirAll(src, 0o755)
	os.WriteFile(filepath.Join(src, "a.apk"), []byte("same"), 0o644)
	os.MkdirAll(dest, 0o755)
	os.WriteFile(filepath.Join(dest, "A.apk"), []byte("same"), 0o644)
	_, act, _, err := placeFile(filepath.Join(src, "a.apk"), dest, "A", ".apk", true, conflictRename)
	if err != nil || act != "dedupe" {
		t.Fatalf("准备去重失败：%v %v", act, err)
	}
	items := []Item{{Source: filepath.Join(src, "a.apk"), FileName: "a.apk", Status: "dedupe", Dest: filepath.Join(dest, "A.apk")}}
	recordRun(state, "manual", items, Summary{Candidates: 1, Deduped: 1}, 1, 2)
	if _, err := undoLast(state); err == nil {
		t.Error("只有去重记录的运行不可撤销")
	}
	if !fileExists(filepath.Join(dest, "A.apk")) {
		t.Error("去重后的目标文件不应被撤销删除")
	}
}

func TestRecordRunAndHistoryLimit(t *testing.T) {
	state := t.TempDir()
	// 没有移动/去重不写历史（坏文件不刷历史）
	items := []Item{{FileName: "bad.apk", Status: "error"}}
	if ok, _ := recordRun(state, "auto", items, Summary{Candidates: 1, Failed: 1}, 1, 2); ok {
		t.Error("没有移动/去重不应写历史")
	}
	// 相同 finishedAt 的 ID 不重复
	moved := []Item{{FileName: "a.apk", Status: "moved", Source: "/x/a.apk", Dest: "/y/a.apk"}}
	for i := 0; i < 35; i++ {
		ok, err := recordRun(state, "auto", moved, Summary{Candidates: 1, Moved: 1}, int64(i), 1000)
		if err != nil || !ok {
			t.Fatalf("recordRun 失败：%v %v", ok, err)
		}
	}
	h := loadHistory(state)
	if len(h.Runs) != maxHistoryRuns {
		t.Errorf("历史上限应为 %d，实际 %d", maxHistoryRuns, len(h.Runs))
	}
	seen := map[string]bool{}
	for _, r := range h.Runs {
		if seen[r.ID] {
			t.Errorf("出现重复的运行 ID：%s", r.ID)
		}
		seen[r.ID] = true
	}
	// 只保留 moved/dedupe/error
	items = []Item{{Status: "plan"}, {Status: "moved"}, {Status: "error"}, {Status: "dedupe"}, {Status: "skip"}}
	got := historyItems(items)
	if len(got) != 3 {
		t.Errorf("historyItems 过滤不符：%+v", got)
	}
	// 历史截断后保持最新在前
	if !strings.HasPrefix(h.Runs[0].ID, "run-1000") {
		t.Errorf("最新记录应排在最前：%s", h.Runs[0].ID)
	}
}

func TestDecodeRequest(t *testing.T) {
	payload := `{"command":"settings.save","all":true,"path":"/a b/c.apk"}`
	for _, enc := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding, base64.URLEncoding, base64.RawURLEncoding} {
		s := enc.EncodeToString([]byte(payload))
		// 模拟 shell 换行折行
		if len(s) > 20 {
			s = s[:20] + "\n" + s[20:]
		}
		req, err := decodeRequest(" " + s + " ")
		if err != nil {
			t.Errorf("编码 %v 解析失败：%v", enc, err)
			continue
		}
		if req.Command != "settings.save" || !req.All || req.Path != "/a b/c.apk" {
			t.Errorf("字段解析不符：%+v", req)
		}
	}
	if _, err := decodeRequest("!!!notbase64!!!"); err == nil {
		t.Error("非法 base64 应报错")
	}
	if _, err := decodeRequest(base64.StdEncoding.EncodeToString([]byte("{bad json"))); err == nil {
		t.Error("非法 JSON 应报错")
	}
}

func TestProcessHoldsAndPreviewReadOnly(t *testing.T) {
	storage := t.TempDir()
	state := filepath.Join(storage, "state")
	src := filepath.Join(storage, "Download")
	os.MkdirAll(state, 0o700)
	os.MkdirAll(src, 0o755)
	cfg := defaultConfig(storage)
	cfg.Source = src
	cfg.ApkDest = filepath.Join(src, "APK")
	cfg.ModuleDest = filepath.Join(src, "模块")
	if err := validateConfig(&cfg, storage); err != nil {
		t.Fatal(err)
	}
	paths := Paths{State: state, Storage: storage}
	modPath := filepath.Join(src, "mymod.zip")
	writeZip(t, modPath, map[string]string{"module.prop": "id=mymod\nname=测试模块\nversion=1.0\n"})
	// 加一个普通 zip 与坏 apk
	writeZip(t, filepath.Join(src, "plain.zip"), map[string]string{"readme.txt": "hi"})
	os.WriteFile(filepath.Join(src, "bad.apk"), []byte("not apk"), 0o644)

	// 保护已存在的模块 zip，同时塞一条指向已删除文件的陈旧保护
	if err := addHold(state, modPath); err != nil {
		t.Fatal(err)
	}
	stale := Hold{Path: filepath.Join(src, "gone.zip"), Size: 1, Mtime: 1, Time: 1}
	holds := append(loadHolds(state), stale)
	if err := saveHolds(state, holds); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(holdsPath(state))

	// 预览：不移动文件、不改写 holds.json（陈旧的也先不动）
	items, sum, err := process(paths, cfg, true, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	if sum.Moved != 0 || sum.Deduped != 0 || sum.Failed != 1 {
		t.Errorf("预览汇总不符（受保护模块应跳过，只有坏 APK 失败）：%+v", sum)
	}
	if len(items) != 1 || items[0].FileName != "bad.apk" || !strings.Contains(items[0].Reason, "APK 解析失败") {
		t.Errorf("预览条目不符：%+v", items)
	}
	if after, _ := os.ReadFile(holdsPath(state)); string(after) != string(before) {
		t.Error("预览不应改写 holds.json")
	}
	if !fileExists(modPath) {
		t.Error("预览不应移动文件")
	}

	// 真正运行：清掉陈旧保护、保留存在文件的保护，并且不移动受保护文件
	_, sum, err = process(paths, cfg, false, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	if sum.Moved != 0 || sum.Failed != 1 {
		t.Errorf("受保护文件不应被移动：%+v", sum)
	}
	holds = loadHolds(state)
	if len(holds) != 1 || holds[0].Path != modPath {
		t.Errorf("应只清理不存在的保护记录：%+v", holds)
	}

	// 关闭模块整理后运行：hold 不能被误清（文件仍在磁盘上）
	cfg2 := cfg
	cfg2.ModuleEnabled = false
	if _, _, err = process(paths, cfg2, false, false, nil); err != nil {
		t.Fatal(err)
	}
	if holds = loadHolds(state); len(holds) != 1 || holds[0].Path != modPath {
		t.Errorf("关闭模块整理不应清掉 hold：%+v", holds)
	}

	// 文件内容变化（长度或 mtime 变了）→ 自动解除保护并整理
	writeZip(t, modPath, map[string]string{"module.prop": "id=mymod\nname=测试模块\nversion=2.0\n"})
	os.Chtimes(modPath, time.Now().Add(2*time.Second), time.Now().Add(2*time.Second))
	items, sum, err = process(paths, cfg, false, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	if sum.Moved != 1 {
		t.Errorf("文件变化后应解除保护并整理：%+v items=%+v", sum, items)
	}
	if !fileExists(filepath.Join(src, "模块", "测试模块_2.0.zip")) {
		t.Errorf("目标文件未生成：%v", listDir(filepath.Join(src, "模块")))
	}
	if len(loadHolds(state)) != 0 {
		t.Errorf("变化后 hold 应被移除：%+v", loadHolds(state))
	}
}

func listDir(dir string) []string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range entries {
		out = append(out, e.Name())
	}
	return out
}

func TestSaveConfigAtomicAndPerm(t *testing.T) {
	state := t.TempDir()
	c := defaultConfig("/sdcard")
	c.ApkDest = "/sdcard/Download/我的 APK"
	if err := saveConfig(state, c); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(configPath(state))
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Errorf("config.json 权限应为 600，实际 %o", fi.Mode().Perm())
	}
	got, err := loadConfig(state, "/sdcard")
	if err != nil || got.ApkDest != c.ApkDest {
		t.Errorf("保存后读取不一致：%+v err=%v", got, err)
	}
	if _, err := os.Stat(configPath(state) + ".tmp"); !os.IsNotExist(err) {
		t.Error("保存完成后不应残留 .tmp")
	}
}
