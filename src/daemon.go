package main

import (
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// daemonMain 常驻循环：按配置的间隔自动扫描，处理刚下载完成的文件。
func daemonMain(paths Paths) error {
	if err := os.MkdirAll(paths.State, 0o700); err != nil {
		return err
	}
	// 单实例：拿不到锁说明已经有一个守护进程在跑。
	dlock, err := acquireLock(filepath.Join(paths.State, "daemon.lock"), false)
	if err != nil {
		return nil
	}
	defer dlock.Release()

	pid := os.Getpid()
	started := time.Now().Unix()
	writeDaemonStatus(paths.State, DaemonStatus{PID: pid, StartedAt: started, HeartbeatAt: started, Version: version})

	tracker := newStabilityTracker()
	var lastScan time.Time
	var cfgMod time.Time
	loaded := false

	for {
		if moduleDisabled(paths.Module) {
			return nil
		}
		now := time.Now()
		mod := fileModTime(configPath(paths.State))
		if !loaded || !mod.Equal(cfgMod) {
			cfgMod = mod
			loaded = true
			lastScan = time.Time{} // 设置变更后立刻按新设置扫描一次
		}

		cfg, cerr := loadConfig(paths.State, paths.Storage)
		if cerr != nil {
			if lastScan.IsZero() || now.Sub(lastScan) >= 5*time.Second {
				writeLastStatus(paths.State, LastStatus{Time: now.Unix(), Trigger: "auto", Error: "配置错误：" + cerr.Error()})
				logLine(paths.State, "配置错误："+cerr.Error())
				lastScan = now
			}
		} else if cfg.AutoSort && (lastScan.IsZero() || now.Sub(lastScan) >= time.Duration(cfg.IntervalSeconds)*time.Second) {
			runAutoOnce(paths, cfg, tracker)
			lastScan = now
		}

		writeDaemonStatus(paths.State, DaemonStatus{PID: pid, StartedAt: started, HeartbeatAt: time.Now().Unix(), Version: version})
		time.Sleep(time.Second)
	}
}

func runAutoOnce(paths Paths, cfg Config, tracker *stabilityTracker) {
	lk, err := acquireLock(filepath.Join(paths.State, "run.lock"), true)
	if err != nil {
		return
	}
	defer lk.Release()

	started := time.Now().Unix()
	items, sum, perr := process(paths, cfg, false, true, tracker)
	finished := time.Now().Unix()
	st := LastStatus{Time: finished, Trigger: "auto", Summary: sum}
	if perr != nil {
		st.Error = perr.Error()
		writeLastStatus(paths.State, st)
		logLine(paths.State, "自动整理失败："+perr.Error())
		return
	}
	st.Items = lastItems(items)
	if _, herr := recordRun(paths.State, "auto", items, sum, started, finished); herr != nil {
		st.Error = "文件已整理，但历史保存失败，本次无法撤销：" + herr.Error()
	}
	writeLastStatus(paths.State, st)
	logLine(paths.State, fmt.Sprintf("自动整理：整理 %d 去重 %d 跳过 %d 失败 %d（候选 %d）", sum.Moved, sum.Deduped, sum.Skipped, sum.Failed, sum.Candidates))
	notifyResult(cfg, sum)
}

// runManual 立即整理一次（不等待稳定时间）。
func runManual(paths Paths, cfg Config, trigger string) (items []Item, sum Summary, saved bool, warning string, err error) {
	lk, lerr := acquireLock(filepath.Join(paths.State, "run.lock"), true)
	if lerr != nil {
		return nil, sum, false, "", lerr
	}
	defer lk.Release()

	started := time.Now().Unix()
	items, sum, err = process(paths, cfg, false, false, nil)
	finished := time.Now().Unix()
	st := LastStatus{Time: finished, Trigger: trigger, Summary: sum}
	if err != nil {
		st.Error = err.Error()
		writeLastStatus(paths.State, st)
		logLine(paths.State, "手动整理失败："+err.Error())
		return items, sum, false, "", err
	}
	st.Items = lastItems(items)
	var herr error
	saved, herr = recordRun(paths.State, trigger, items, sum, started, finished)
	if herr != nil {
		warning = "文件已整理，但历史保存失败，本次无法撤销：" + herr.Error()
		st.Error = warning
	}
	writeLastStatus(paths.State, st)
	logLine(paths.State, fmt.Sprintf("手动整理：整理 %d 去重 %d 跳过 %d 失败 %d（候选 %d）", sum.Moved, sum.Deduped, sum.Skipped, sum.Failed, sum.Candidates))
	notifyResult(cfg, sum)
	return items, sum, saved, warning, nil
}
