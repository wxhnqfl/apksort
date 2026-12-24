package main

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const version = "1.9"

type Snapshot struct {
	Version        string      `json:"version"`
	Settings       Config      `json:"settings"`
	ServiceRunning bool        `json:"serviceRunning"`
	Last           *LastStatus `json:"last"`
	History        []Run       `json:"history"`
	Holds          []Hold      `json:"holds"`
	HistoryError   string      `json:"historyError,omitempty"`
	HoldsError     string      `json:"holdsError,omitempty"`
}

type apiResp struct {
	Ok    bool   `json:"ok"`
	Data  any    `json:"data,omitempty"`
	Error string `json:"error,omitempty"`
}

type apiReq struct {
	Command  string          `json:"command"`
	Settings *Config         `json:"settings,omitempty"`
	Path     string          `json:"path,omitempty"`
	All      bool            `json:"all,omitempty"`
	RunID    string          `json:"runId,omitempty"`
	Backup   json.RawMessage `json:"backup,omitempty"`
}

func main() {
	var paths Paths
	fs := flag.NewFlagSet("apksort", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	fs.StringVar(&paths.State, "state", "/data/adb/apksort", "状态目录")
	fs.StringVar(&paths.Storage, "storage", "/sdcard", "共享存储根目录")
	fs.StringVar(&paths.Module, "module", "", "模块目录（用于检测禁用/卸载标记）")
	if err := fs.Parse(os.Args[1:]); err != nil {
		os.Exit(2)
	}
	args := fs.Args()
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, "用法：apksort [--state DIR] [--storage DIR] [--module DIR] <init|daemon|run|request|version>")
		os.Exit(2)
	}
	switch args[0] {
	case "version":
		fmt.Println("apksort", version)
	case "init":
		if err := initState(paths); err != nil {
			fmt.Fprintln(os.Stderr, "初始化失败："+err.Error())
			os.Exit(1)
		}
	case "daemon":
		if err := daemonMain(paths); err != nil {
			fmt.Fprintln(os.Stderr, "守护进程退出："+err.Error())
			os.Exit(1)
		}
	case "run":
		if err := cliRun(paths); err != nil {
			fmt.Fprintln(os.Stderr, "整理失败："+err.Error())
			os.Exit(1)
		}
	case "request":
		if len(args) < 2 {
			emitErr(errors.New("缺少请求内容"))
			return
		}
		handleRequest(paths, args[1])
	default:
		fmt.Fprintln(os.Stderr, "未知命令："+args[0])
		os.Exit(2)
	}
}

func initState(paths Paths) error {
	if err := os.MkdirAll(paths.State, 0o700); err != nil {
		return fmt.Errorf("无法创建状态目录：%v", err)
	}
	// 目录已存在时 MkdirAll 不会改权限，这里再收紧一次，保证状态目录只有本应用可访问。
	if err := os.Chmod(paths.State, 0o700); err != nil {
		return fmt.Errorf("无法设置状态目录权限：%v", err)
	}
	if _, err := os.Stat(configPath(paths.State)); os.IsNotExist(err) {
		if err := saveConfig(paths.State, defaultConfig(paths.Storage)); err != nil {
			return fmt.Errorf("无法写入默认设置：%v", err)
		}
	}
	if _, err := os.Stat(historyPath(paths.State)); os.IsNotExist(err) {
		if err := saveHistory(paths.State, History{Runs: []Run{}}); err != nil {
			return fmt.Errorf("无法写入历史文件：%v", err)
		}
	}
	return nil
}

func emitOK(data any) {
	b, _ := json.Marshal(apiResp{Ok: true, Data: data})
	os.Stdout.Write(append(b, '\n'))
}

func emitErr(err error) {
	b, _ := json.Marshal(apiResp{Ok: false, Error: err.Error()})
	os.Stdout.Write(append(b, '\n'))
}

func decodeRequest(payload string) (apiReq, error) {
	s := strings.TrimSpace(payload)
	s = strings.Map(func(r rune) rune {
		if r == '\n' || r == '\r' || r == ' ' || r == '\t' {
			return -1
		}
		return r
	}, s)
	var raw []byte
	var err error
	for _, enc := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding, base64.URLEncoding, base64.RawURLEncoding} {
		raw, err = enc.DecodeString(s)
		if err == nil {
			break
		}
	}
	if err != nil {
		return apiReq{}, errors.New("请求编码无效")
	}
	var req apiReq
	if err := json.Unmarshal(raw, &req); err != nil {
		return apiReq{}, fmt.Errorf("请求 JSON 无效：%v", err)
	}
	return req, nil
}

// withRunLock 在 run.lock 保护下执行会改文件/历史/保护列表的操作，
// 避免和守护进程的自动整理或手动整理同时改同一批文件。
func withRunLock(paths Paths, fn func() error) error {
	lk, err := acquireLock(filepath.Join(paths.State, "run.lock"), true)
	if err != nil {
		return fmt.Errorf("等待整理任务结束失败：%v", err)
	}
	defer lk.Release()
	return fn()
}

func handleRequest(paths Paths, payload string) {
	req, err := decodeRequest(payload)
	if err != nil {
		emitErr(err)
		return
	}
	switch req.Command {
	case "snapshot":
		cfg, err := loadConfig(paths.State, paths.Storage)
		if err != nil {
			emitErr(err)
			return
		}
		h, herr := readHistory(paths.State)
		holds, holdErr := readHolds(paths.State)
		if holds == nil {
			holds = []Hold{}
		}
		snap := Snapshot{
			Version:        version,
			Settings:       cfg,
			ServiceRunning: serviceRunning(paths.State),
			Last:           readLastStatus(paths.State),
			History:        h.Runs,
			Holds:          holds,
		}
		if herr != nil {
			snap.HistoryError = herr.Error()
		}
		if holdErr != nil {
			snap.HoldsError = holdErr.Error()
		}
		emitOK(snap)
	case "settings.save":
		if req.Settings == nil {
			emitErr(errors.New("缺少设置内容"))
			return
		}
		cfg := *req.Settings
		// 旧版网页（schema 1）提交的配置按新版迁移后保存；已是新版则原样校验，未知分类要报错。
		if cfg.Schema < configSchema {
			migrateConfig(&cfg, paths.Storage)
		}
		if err := validateConfig(&cfg, paths.Storage); err != nil {
			emitErr(err)
			return
		}
		if err := saveConfig(paths.State, cfg); err != nil {
			emitErr(fmt.Errorf("保存失败：%v", err))
			return
		}
		emitOK(cfg)
	case "service.start":
		res, serr := startService(paths)
		if serr != nil {
			emitErr(serr)
			return
		}
		emitOK(res)
	case "preview":
		cfg, err := loadConfig(paths.State, paths.Storage)
		if err != nil {
			emitErr(err)
			return
		}
		items, sum, perr := process(paths, cfg, true, false, nil)
		if perr != nil {
			emitErr(perr)
			return
		}
		if items == nil {
			items = []Item{}
		}
		emitOK(map[string]any{"summary": sum, "items": items})
	case "run":
		cfg, err := loadConfig(paths.State, paths.Storage)
		if err != nil {
			emitErr(err)
			return
		}
		items, sum, saved, warning, rerr := runManual(paths, cfg, "manual")
		if rerr != nil {
			emitErr(rerr)
			return
		}
		if items == nil {
			items = []Item{}
		}
		emitOK(map[string]any{"summary": sum, "items": items, "saved": saved, "warning": warning})
	case "undo":
		var res UndoResult
		var uerr error
		if lerr := withRunLock(paths, func() error {
			res, uerr = undoRun(paths.State, req.RunID)
			return nil
		}); lerr != nil {
			emitErr(lerr)
			return
		}
		if uerr != nil {
			if res.RunID != "" {
				emitOK(map[string]any{"result": res, "warning": uerr.Error()})
				return
			}
			emitErr(uerr)
			return
		}
		emitOK(map[string]any{"result": res})
	case "holds.release":
		var holds []Hold
		if lerr := withRunLock(paths, func() error {
			var herr error
			holds, herr = releaseHolds(paths.State, req.Path, req.All)
			return herr
		}); lerr != nil {
			emitErr(lerr)
			return
		}
		if holds == nil {
			holds = []Hold{}
		}
		emitOK(map[string]any{"holds": holds})
	case "history.clear":
		if lerr := withRunLock(paths, func() error {
			return saveHistory(paths.State, History{Runs: []Run{}})
		}); lerr != nil {
			emitErr(lerr)
			return
		}
		emitOK(map[string]any{"cleared": true})
	case "backup.export":
		b, berr := makeBackup(paths.State, paths.Storage)
		if berr != nil {
			emitErr(berr)
			return
		}
		emitOK(map[string]any{"backup": b, "fileName": fmt.Sprintf("apksort-备份-%s.json", time.Now().Format("20060102-150405"))})
	case "backup.import":
		if len(req.Backup) == 0 {
			emitErr(errors.New("缺少备份内容"))
			return
		}
		if lerr := withRunLock(paths, func() error {
			return restoreBackup(paths.State, paths.Storage, req.Backup)
		}); lerr != nil {
			emitErr(lerr)
			return
		}
		emitOK(map[string]any{"restored": true})
	case "log.read":
		emitOK(map[string]any{"log": readLog(paths.State)})
	default:
		emitErr(fmt.Errorf("未知命令：%s", req.Command))
	}
}

func cliRun(paths Paths) error {
	if err := initState(paths); err != nil {
		return err
	}
	cfg, err := loadConfig(paths.State, paths.Storage)
	if err != nil {
		return err
	}
	items, sum, _, warning, err := runManual(paths, cfg, "manual")
	if err != nil {
		return err
	}
	if warning != "" {
		fmt.Println("警告：" + warning)
	}
	fmt.Printf("整理完成：整理 %d 个，去重 %d 个，失败 %d 个\n", sum.Moved, sum.Deduped, sum.Failed)
	for _, it := range items {
		if it.Status == "moved" || it.Status == "dedupe" {
			fmt.Printf("  [%s] %s → %s\n", it.Status, it.FileName, it.Dest)
		} else if it.Status == "error" {
			fmt.Printf("  [失败] %s：%s\n", it.FileName, it.Reason)
		}
	}
	if sum.Moved == 0 && sum.Deduped == 0 && sum.Failed == 0 {
		fmt.Println("没有需要整理的新文件。")
	}
	return nil
}
