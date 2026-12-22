package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"time"
)

// Backup 是 WebUI「导出备份」生成的内容：当前设置 + 整理历史 + 撤销保护。
// 只含文本元数据，不包含任何文件内容；导入会覆盖当前设置与历史。
type Backup struct {
	Kind      string  `json:"kind"`
	Version   string  `json:"version"`
	CreatedAt int64   `json:"createdAt"`
	Settings  Config  `json:"settings"`
	History   History `json:"history"`
	Holds     []Hold  `json:"holds"`
}

func makeBackup(state, storage string) (Backup, error) {
	cfg, err := loadConfig(state, storage)
	if err != nil {
		return Backup{}, err
	}
	h, herr := readHistory(state)
	if herr != nil {
		return Backup{}, herr
	}
	holds, hoerr := readHolds(state)
	if hoerr != nil {
		return Backup{}, hoerr
	}
	if holds == nil {
		holds = []Hold{}
	}
	return Backup{Kind: "apksort-backup", Version: version, CreatedAt: time.Now().Unix(), Settings: cfg, History: h, Holds: holds}, nil
}

// restoreBackup 校验并写入备份。run.lock 已由调用方持有；写入顺序为设置 → 历史 → 保护，
// 任何一步失败都会报告，不会假装成功。恢复后自动整理按新设置运行。
func restoreBackup(state, storage string, raw []byte) error {
	if len(raw) > 4*1024*1024 {
		return errors.New("备份文件过大（上限 4 MB）")
	}
	var b Backup
	if err := json.Unmarshal(raw, &b); err != nil {
		return fmt.Errorf("备份文件不是合法 JSON：%v", err)
	}
	if b.Kind != "apksort-backup" {
		return errors.New("不是 apksort 备份文件")
	}
	cfg := b.Settings
	if cfg.Schema < configSchema {
		migrateConfig(&cfg, storage)
	}
	if err := validateConfig(&cfg, storage); err != nil {
		return fmt.Errorf("备份里的设置无效：%v", err)
	}
	h := b.History
	if h.Runs == nil {
		h.Runs = []Run{}
	}
	holds := b.Holds
	if holds == nil {
		holds = []Hold{}
	}
	if err := saveConfig(state, cfg); err != nil {
		return fmt.Errorf("恢复设置失败：%v", err)
	}
	if err := saveHistory(state, h); err != nil {
		return fmt.Errorf("恢复历史失败：%v", err)
	}
	if err := saveHolds(state, holds); err != nil {
		return fmt.Errorf("恢复撤销保护失败：%v", err)
	}
	return nil
}

func configFileExists(state string) bool {
	_, err := os.Stat(configPath(state))
	return err == nil
}
