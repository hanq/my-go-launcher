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

	// 交互终端中正在执行（未完成）的指令也应阻止退出
	delete(a.runner.procs, "c1")
	s := &shellSession{info: ShellSessionInfo{ID: "s1", WorkspaceID: "ws1", CommandID: "c2"}}
	s.pendingMarkers = []string{shellMarkerPrefix + "1" + shellMarkerSuffix}
	a.shell.sessions["c2"] = s
	if names := a.runningItems("ws1"); len(names) != 1 || !strings.Contains(names[0], "idle-app") {
		t.Fatalf("shell runningItems = %v", names)
	}
	if err := a.RequestQuit("ws1"); err == nil {
		t.Fatal("RequestQuit should be blocked by running shell command")
	}

	// 其他工作区运行不影响当前工作区退出判断
	if names := a.runningItems("ws-other"); len(names) != 0 {
		t.Fatalf("other workspace runningItems = %v", names)
	}
}
