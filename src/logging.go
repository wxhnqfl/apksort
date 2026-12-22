package main

import (
	"os"
	"path/filepath"
	"strings"
	"time"
)

const maxLogBytes = 256 * 1024 // 日志保留最近 256 KB，避免长期运行无限增长

func logPath(state string) string { return filepath.Join(state, "apksort.log") }

// logLine 追加一行运行日志，超过上限时保留末尾；写入失败不影响整理本身。
func logLine(state, msg string) {
	path := logPath(state)
	if fi, err := os.Stat(path); err == nil && fi.Size() > maxLogBytes {
		if data, rerr := os.ReadFile(path); rerr == nil {
			keep := data[len(data)-maxLogBytes/2:]
			if i := indexByte(keep, '\n'); i >= 0 && i+1 < len(keep) {
				keep = keep[i+1:]
			}
			_ = os.WriteFile(path, keep, 0o600)
		}
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	_, _ = f.WriteString(time.Now().Format("01-02 15:04:05") + " " + strings.ReplaceAll(msg, "\n", " ") + "\n")
}

func indexByte(b []byte, c byte) int {
	for i, x := range b {
		if x == c {
			return i
		}
	}
	return -1
}

// readLog 读取日志末尾，最多 64 KB，供 WebUI「日志」页展示。
func readLog(state string) string {
	data, err := os.ReadFile(logPath(state))
	if err != nil {
		return ""
	}
	if len(data) > 64*1024 {
		data = data[len(data)-64*1024:]
		if i := indexByte(data, '\n'); i >= 0 && i+1 < len(data) {
			data = data[i+1:]
		}
	}
	return string(data)
}
