package main

import (
	"context"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// notifyResult 在开启“整理后通知”时，用系统 cmd 发一条通知。
// 只做尽力而为：通知失败不影响整理结果，也不写入 last.json 的错误。
func notifyResult(cfg Config, sum Summary) {
	if !cfg.Notify {
		return
	}
	if sum.Moved == 0 && sum.Deduped == 0 && sum.Failed == 0 {
		return
	}
	bin, err := exec.LookPath("cmd")
	if err != nil {
		// 守护进程的 PATH 偶尔不含 /system/bin，直接退回绝对路径。
		if _, serr := os.Stat("/system/bin/cmd"); serr != nil {
			return
		}
		bin = "/system/bin/cmd"
	}
	text := notifyText(sum)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_ = exec.CommandContext(ctx, bin, "notification", "post",
		"-S", "bigtext", "-t", "APK 与模块整理", "apksort", text).Run()
}

// notifyText 生成通知正文，保持一句话说明这次做了什么。
func notifyText(sum Summary) string {
	parts := make([]string, 0, 4)
	if sum.Moved > 0 {
		item := "已整理 " + strconv.Itoa(sum.Moved) + " 个文件"
		if sum.Overwritten > 0 {
			item += "（覆盖 " + strconv.Itoa(sum.Overwritten) + "）"
		}
		parts = append(parts, item)
	}
	if sum.Deduped > 0 {
		parts = append(parts, "去重 "+strconv.Itoa(sum.Deduped))
	}
	if sum.Skipped > 0 {
		parts = append(parts, "跳过 "+strconv.Itoa(sum.Skipped))
	}
	if sum.Failed > 0 {
		parts = append(parts, "失败 "+strconv.Itoa(sum.Failed)+" 个，打开 WebUI 查看原因")
	}
	if len(parts) == 0 {
		return "本次没有需要整理的文件"
	}
	return strings.Join(parts, "，")
}
