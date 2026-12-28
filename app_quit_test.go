package main

import (
	"strings"
	"testing"
)

func TestRequestQuitBlockedByRunningProcesses(t *testing.T) {
	ws := &Workspace{
		ID:   "ws1",
		Name: "demo",
		Commands: []*LaunchCommand{
			{ID: "c1", Name: "panel-app"},
			{ID: "c2", Name: "idle-app"},
		},
	}
	a := &App{
		store:  &Store{data: &stateFile{Workspaces: []*Workspace{ws}}},
		runner: NewRunner(nil),
		shell:  NewShellManager(nil),
	}
	// 模拟启动指令 c1 正在运行
	a.runner.procs["c1"] = &proc{appID: "c1", done: make(chan struct{})}
	a.SetActiveWorkspace("ws1")

	if names := a.runningItems("ws1"); len(names) != 1 || names[0] != "panel-app" {
		t.Fatalf("runningItems = %v", names)
	}
	err := a.RequestQuit("ws1")
	if err == nil || !strings.Contains(err.Error(), "panel-app") {
		t.Fatalf("RequestQuit should be blocked, err=%v", err)
	}

	// 终端会话不参与退出保护：PTY 模式下后端无法感知 shell 内是否有命令在执行
	//（已知行为变化），故不构造终端阻塞场景。

	// 其他工作区运行不影响当前工作区退出判断
	if names := a.runningItems("ws-other"); len(names) != 0 {
		t.Fatalf("other workspace runningItems = %v", names)
	}
}
