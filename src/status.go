package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

// DaemonStatus 是守护进程心跳，写入 state/daemon.json。
type DaemonStatus struct {
	PID         int    `json:"pid"`
	StartedAt   int64  `json:"startedAt"`
	HeartbeatAt int64  `json:"heartbeatAt"`
	Version     string `json:"version"`
}

// LastStatus 是最近一次扫描/整理的结果，写入 state/last.json。
type LastStatus struct {
	Time    int64   `json:"time"`
	Trigger string  `json:"trigger"`
	Summary Summary `json:"summary"`
	Error   string  `json:"error,omitempty"`
	Items   []Item  `json:"items,omitempty"`
}

func daemonStatusPath(state string) string { return filepath.Join(state, "daemon.json") }
func lastStatusPath(state string) string   { return filepath.Join(state, "last.json") }

// atomicWriteFile 用独立临时文件原子替换目标，避免多个请求同时写时共用 .tmp 相互干扰。
func atomicWriteFile(path string, data []byte, perm os.FileMode) (err error) {
	f, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".tmp-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer func() {
		_ = f.Close()
		if err != nil {
			_ = os.Remove(tmp)
		}
	}()
	if err = f.Chmod(perm); err != nil {
		return err
	}
	if _, err = f.Write(data); err != nil {
		return err
	}
	if err = f.Sync(); err != nil {
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	if err = os.Rename(tmp, path); err != nil {
		return err
	}
	return nil
}

func writeJSONAtomic(path string, v any) {
	data, err := json.Marshal(v)
	if err != nil {
		return
	}
	_ = atomicWriteFile(path, data, 0o600)
}

func writeDaemonStatus(state string, st DaemonStatus) {
	writeJSONAtomic(daemonStatusPath(state), st)
}

func readDaemonStatus(state string) *DaemonStatus {
	data, err := os.ReadFile(daemonStatusPath(state))
	if err != nil {
		return nil
	}
	var st DaemonStatus
	if json.Unmarshal(data, &st) != nil {
		return nil
	}
	return &st
}

func writeLastStatus(state string, st LastStatus) {
	if st.Items == nil {
		st.Items = []Item{}
	}
	writeJSONAtomic(lastStatusPath(state), st)
}

func readLastStatus(state string) *LastStatus {
	data, err := os.ReadFile(lastStatusPath(state))
	if err != nil {
		return nil
	}
	var st LastStatus
	if json.Unmarshal(data, &st) != nil || st.Time == 0 {
		return nil
	}
	return &st
}

// serviceRunning 判断守护进程是否存活：心跳在 20 秒内且进程还存在。
func serviceRunning(state string) bool {
	st := readDaemonStatus(state)
	if st == nil || st.PID <= 0 {
		return false
	}
	if time.Now().Unix()-st.HeartbeatAt > 20 {
		return false
	}
	if err := syscall.Kill(st.PID, 0); err != nil {
		return false
	}
	return true
}

func fileModTime(path string) time.Time {
	fi, err := os.Stat(path)
	if err != nil {
		return time.Time{}
	}
	return fi.ModTime()
}

type fileLock struct{ f *os.File }

func acquireLock(path string, block bool) (*fileLock, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	how := syscall.LOCK_EX
	if !block {
		how |= syscall.LOCK_NB
	}
	if err := syscall.Flock(int(f.Fd()), how); err != nil {
		f.Close()
		return nil, err
	}
	return &fileLock{f: f}, nil
}

func (l *fileLock) Release() {
	if l == nil || l.f == nil {
		return
	}
	_ = syscall.Flock(int(l.f.Fd()), syscall.LOCK_UN)
	_ = l.f.Close()
	l.f = nil
}

func moduleDisabled(module string) bool {
	if module == "" {
		return false
	}
	if _, err := os.Stat(module); os.IsNotExist(err) {
		return true
	}
	for _, flag := range []string{"disable", "remove"} {
		if _, err := os.Stat(filepath.Join(module, flag)); err == nil {
			return true
		}
	}
	return false
}
