package main

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/shogo82148/androidbinary"
	"github.com/shogo82148/androidbinary/apk"
)

// Meta 是从 APK 或模块 zip 中提取出的命名信息。
type Meta struct {
	Name     string // 应用名 / 模块名称
	Version  string // versionName / version
	Code     string // versionCode
	Package  string // 包名 / 模块 id
	Author   string
	Original string // 原文件名（不含扩展名）
}

// parseAPK 读取 APK 的真实应用名与版本号，优先使用简体中文资源。
func parseAPK(path string) (meta Meta, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("APK 解析异常：%v", r)
		}
	}()
	a, err := apk.OpenFile(path)
	if err != nil {
		return Meta{}, fmt.Errorf("不是有效的 APK：%v", err)
	}
	defer a.Close()

	m := a.Manifest()
	pkg, _ := m.Package.String()
	pkg = strings.TrimSpace(pkg)
	ver, _ := m.VersionName.String()
	ver = strings.TrimSpace(ver)
	code := ""
	if n, e := m.VersionCode.Int32(); e == nil && n > 0 {
		code = strconv.FormatInt(int64(n), 10)
	}

	configs := []*androidbinary.ResTableConfig{
		{Language: [2]uint8{'z', 'h'}, Country: [2]uint8{'C', 'N'}},
		{Language: [2]uint8{'z', 'h'}},
		nil,
	}
	label := ""
	for _, c := range configs {
		s, e := a.Label(c)
		if e != nil {
			continue
		}
		s = strings.TrimSpace(s)
		if s != "" && !strings.HasPrefix(s, "@") {
			label = s
			break
		}
	}
	if label == "" {
		label = pkg
	}
	if label == "" {
		return Meta{}, fmt.Errorf("APK 中没有找到应用名")
	}
	meta = Meta{
		Name:    label,
		Version: ver,
		Code:    code,
		Package: pkg,
	}
	return meta, nil
}
