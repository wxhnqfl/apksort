package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

// ServiceStartResult 返回后台服务的真实存活状态，而不是只报告“已发起启动”。
type ServiceStartResult struct {
	Started        bool `json:"started"`
	AlreadyRunning bool `json:"alreadyRunning"`
	ServiceRunning bool `json:"serviceRunning"`
	PID            int  `json:"pid,omitempty"`
}

// startService 以独立会话启动守护进程， stdin/stdout/stderr 全部脱离 WebUI 请求，
// 防止 KernelSU exec 一直等待子进程。守护进程自身仍通过 daemon.lock 保证单实例。
func startService(paths Paths) (ServiceStartResult, error) {
	if moduleDisabled(paths.Module) {
		return ServiceStartResult{}, errors.New("模块已禁用或已标记卸载，不能启动后台服务")
	}
	if serviceRunning(paths.State) {
		st := readDaemonStatus(paths.State)
		res := ServiceStartResult{AlreadyRunning: true, ServiceRunning: true}
		if st != nil {
			res.PID = st.PID
		}
		return res, nil
	}
	if err := initState(paths); err != nil {
		return ServiceStartResult{}, fmt.Errorf("启动前初始化失败：%v", err)
	}
	exe, err := os.Executable()
	if err != nil {
		return ServiceStartResult{}, fmt.Errorf("无法定位后台程序：%v", err)
	}
	logPath := filepath.Join(paths.State, "service.log")
	logFile, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return ServiceStartResult{}, fmt.Errorf("无法打开服务日志：%v", err)
	}
	defer logFile.Close()
	_ = logFile.Chmod(0o600)
	nullFile, err := os.Open(os.DevNull)
	if err != nil {
		return ServiceStartResult{}, err
	}
	defer nullFile.Close()

	args := []string{exe, "--state", paths.State, "--storage", paths.Storage}
	if paths.Module != "" {
		args = append(args, "--module", paths.Module)
	}
	args = append(args, "daemon")
	proc, err := os.StartProcess(exe, args, &os.ProcAttr{
		Dir:   "/",
		Env:   os.Environ(),
		Files: []*os.File{nullFile, logFile, logFile},
		Sys:   &syscall.SysProcAttr{Setsid: true},
	})
	if err != nil {
		return ServiceStartResult{}, fmt.Errorf("后台进程创建失败：%v", err)
	}
	_ = proc.Release()

	// 启动请求会等待真实心跳，避免进程刚创建就退出却向 WebUI 假报成功。
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		if serviceRunning(paths.State) {
			st := readDaemonStatus(paths.State)
			res := ServiceStartResult{Started: true, ServiceRunning: true}
			if st != nil {
				res.PID = st.PID
			}
			return res, nil
		}
		time.Sleep(50 * time.Millisecond)
	}
	return ServiceStartResult{}, fmt.Errorf("后台服务未通过启动检查，请查看 %s", logPath)
}
