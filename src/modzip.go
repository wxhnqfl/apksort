package main

import (
	"archive/zip"
	"bufio"
	"fmt"
	"io"
	"strings"
)

// ModuleInfo 是 Magisk / KernelSU 模块 module.prop 中的身份信息。
type ModuleInfo struct {
	ID          string
	Name        string
	Version     string
	VersionCode string
	Author      string
	MinKSU      string
	Description string
}

// parseModuleZip 判断 zip 是否为模块包。
// 返回值：info 非空表示是模块；info 为 nil 且 err 为 nil 表示普通 zip（不处理）。
func parseModuleZip(path string) (*ModuleInfo, error) {
	zr, err := zip.OpenReader(path)
	if err != nil {
		return nil, fmt.Errorf("zip 无法打开：%v", err)
	}
	defer zr.Close()

	var propFile *zip.File
	for _, f := range zr.File {
		name := strings.TrimPrefix(strings.ReplaceAll(f.Name, "\\", "/"), "./")
		if name == "module.prop" {
			propFile = f
			break
		}
	}
	if propFile == nil {
		return nil, nil
	}
	rc, err := propFile.Open()
	if err != nil {
		return nil, fmt.Errorf("module.prop 无法读取：%v", err)
	}
	defer rc.Close()

	info := &ModuleInfo{}
	// 多读 1 字节用于识别截断；不能静默使用读了一半的 module.prop。
	lr := &io.LimitedReader{R: rc, N: 64*1024 + 1}
	sc := bufio.NewScanner(lr)
	first := true
	for sc.Scan() {
		line := sc.Text()
		if first {
			line = strings.TrimPrefix(line, "\uFEFF")
			first = false
		}
		line = strings.TrimSpace(strings.TrimSuffix(line, "\r"))
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		eq := strings.IndexByte(line, '=')
		if eq <= 0 {
			continue
		}
		key := strings.TrimSpace(line[:eq])
		val := strings.TrimSpace(line[eq+1:])
		switch key {
		case "id":
			info.ID = val
		case "name":
			info.Name = val
		case "version":
			info.Version = val
		case "versionCode":
			info.VersionCode = val
		case "author":
			info.Author = val
		case "minKernelSUVersion":
			info.MinKSU = val
		case "description":
			info.Description = val
		}
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("module.prop 读取失败：%v", err)
	}
	if lr.N <= 0 {
		return nil, fmt.Errorf("module.prop 过大（超过 64KB）")
	}
	if info.ID == "" && info.Name == "" && info.Version == "" {
		return nil, fmt.Errorf("module.prop 内容为空或格式不正确")
	}
	if info.Name == "" {
		info.Name = info.ID
	}
	if info.Name == "" {
		return nil, fmt.Errorf("module.prop 缺少模块名称")
	}
	return info, nil
}
