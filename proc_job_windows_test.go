//go:build windows

package main

import (
	"os/exec"
	"syscall"
	"testing"
	"time"
)

func TestChildJobKillsOnClose(t *testing.T) {
	job := newKillOnCloseJob()
	if job == 0 {
		t.Fatal("CreateJobObject failed")
	}
	cmd := exec.Command("cmd.exe", "/C", "ping -n 30 127.0.0.1 >nul")
	hideWindow(cmd)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	if !assignProcessToJob(job, cmd.Process.Pid) {
		_ = syscall.CloseHandle(job)
		_ = cmd.Process.Kill()
		t.Fatal("AssignProcessToJobObject failed")
	}
	// 作业句柄关闭应触发 KILL_ON_JOB_CLOSE，终止作业内进程
	_ = syscall.CloseHandle(job)
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		_ = cmd.Process.Kill()
		t.Fatal("process not killed after closing job handle")
	}
}
