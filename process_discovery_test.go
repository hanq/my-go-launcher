package main

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// 验证系统进程匹配规则：路径优先，名称匹配限定在临时构建/模块目录内
func TestMatchCommandProcess(t *testing.T) {
	root := t.TempDir()
	mainDir := filepath.Join(root, "cmd", "demoapp")
	cmd := &LaunchCommand{
		ID:         "abc12345",
		Name:       "demo",
		MainDir:    mainDir,
		ModuleDir:  root,
		ModulePath: "example.com/demo",
		MainFile:   filepath.Join(mainDir, "main.go"),
	}
	names := commandProcessNames(cmd)

	cases := []struct {
		name string
		proc systemProcess
		want bool
	}{
		{"应用目录内可执行文件", systemProcess{PID: 101, Executable: filepath.Join(mainDir, "demoapp")}, true},
		{"模块目录内同名产物", systemProcess{PID: 102, Executable: filepath.Join(root, "demoapp.exe")}, true},
		{"模块目录内异名产物", systemProcess{PID: 103, Executable: filepath.Join(root, "other-tool")}, false},
		{"无关进程", systemProcess{PID: 104, Executable: filepath.Join(root, "..", "unrelated", "tool")}, false},
		{"启动器临时构建", systemProcess{PID: 105, Executable: filepath.Join(os.TempDir(), "go-launcher", "abc12345.exe")}, true},
		{"go run 临时构建", systemProcess{PID: 106, Executable: filepath.Join(os.TempDir(), "go-build999", "b001", "exe", "demoapp")}, true},
		{"环境变量标记", systemProcess{PID: 107, Executable: filepath.Join(root, "..", "elsewhere", "app"), Env: "GOLAUNCHER_APP_DIR=" + mainDir + "\x00"}, true},
		{"go run 临时 main.exe 且工作目录一致", systemProcess{PID: 108, Executable: filepath.Join(os.TempDir(), "go-build1", "b001", "exe", "main.exe"), Cwd: mainDir}, true},
		{"go run 临时 main.exe 但工作目录不符", systemProcess{PID: 109, Executable: filepath.Join(os.TempDir(), "go-build1", "b001", "exe", "main.exe"), Cwd: filepath.Join(root, "other")}, false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			reason := matchCommandProcess(cmd, names, tc.proc)
			if (reason != "") != tc.want {
				t.Fatalf("match=%q, want matched=%v", reason, tc.want)
			}
		})
	}
}

// 通用名称（main/go/node…）不应仅凭进程名匹配，避免误杀
func TestGenericProcessNameNotMatched(t *testing.T) {
	root := t.TempDir()
	cmd := &LaunchCommand{ID: "id123456", MainDir: filepath.Join(root, "main"), ModuleDir: root, ModulePath: "example.com/x"}
	names := commandProcessNames(cmd)
	if names["main"] {
		t.Fatalf("main 属于通用名称，不应参与名称匹配")
	}
	proc := systemProcess{PID: 200, Executable: filepath.Join(os.TempDir(), "go-build1", "b001", "exe", "main")}
	if reason := matchCommandProcess(cmd, names, proc); reason != "" {
		t.Fatalf("通用名称不应匹配，got %q", reason)
	}
}

// 验证子进程树识别：仅包含已记录锚点的后代，且被复用为非 go 进程的 LastPID 不参与
func TestCommandDescendantPIDs(t *testing.T) {
	procs := []systemProcess{
		{PID: 10, ParentPID: 1, Executable: `C:\Go\bin\go.exe`},
		{PID: 11, ParentPID: 10, Executable: `C:\Temp\go-build1\exe\main.exe`},
		{PID: 12, ParentPID: 11, Executable: `C:\Temp\child.exe`},
		{PID: 20, ParentPID: 1, Executable: `C:\Windows\notepad.exe`},
		{PID: 21, ParentPID: 20, Executable: `C:\Windows\calc.exe`},
	}
	// LastPID 指向 go.exe 时，其子孙进程均纳入
	cmd := &LaunchCommand{LastPID: 10}
	desc := commandDescendantPIDs(cmd, procs, nil)
	if !desc[11] || !desc[12] || desc[21] {
		t.Fatalf("后代集合错误: %v", desc)
	}
	// LastPID 已被非 go 进程复用（notepad）时，不把它的子进程算进来
	cmd = &LaunchCommand{LastPID: 20}
	desc = commandDescendantPIDs(cmd, procs, nil)
	if desc[21] {
		t.Fatalf("复用 PID 不应命中: %v", desc)
	}
	// 显式传入的托管锚点不受复用校验限制
	desc = commandDescendantPIDs(&LaunchCommand{}, procs, []int{20})
	if !desc[21] {
		t.Fatalf("显式锚点应命中子进程: %v", desc)
	}
}

// 路径包含匹配必须带边界，app 不能命中 app2
func TestContainsPathBoundary(t *testing.T) {
	base := filepath.Join(t.TempDir(), "app")
	if !containsPath("run "+base+string(os.PathSeparator)+"bin", base) {
		t.Fatal("应匹配完整路径")
	}
	if containsPath("run "+base+"2"+string(os.PathSeparator)+"bin", base) {
		t.Fatal("不应匹配前缀相似的路径")
	}
}

// 验证平台进程枚举可用（当前进程必须能被列出）
func TestListSystemProcesses(t *testing.T) {
	procs, err := listSystemProcesses()
	if err != nil {
		t.Fatalf("listSystemProcesses: %v", err)
	}
	self := os.Getpid()
	var found *systemProcess
	for i := range procs {
		if procs[i].PID == self {
			found = &procs[i]
			break
		}
	}
	if found == nil {
		t.Fatalf("系统进程列表未包含当前进程 PID %d（共 %d 项）", self, len(procs))
	}
	if found.ParentPID <= 0 {
		t.Fatalf("未读取到当前进程的父 PID: %+v", found)
	}
	if runtime.GOOS == "windows" && (found.Cwd == "" || found.CommandLine == "") {
		t.Fatalf("Windows PEB 读取失败，Cwd=%q CommandLine=%q", found.Cwd, found.CommandLine)
	}
}
