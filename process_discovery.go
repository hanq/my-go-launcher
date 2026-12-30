package main

import (
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
)

// ProcessInfo 在系统中发现的、疑似属于某条启动指令的进程
type ProcessInfo struct {
	PID         int    `json:"pid"`
	Executable  string `json:"executable"`
	CommandLine string `json:"commandLine"`
	Reason      string `json:"reason"`
}

// systemProcess 平台进程表的统一快照
type systemProcess struct {
	PID         int
	ParentPID   int
	Executable  string
	CommandLine string
	Cwd         string // 工作目录（Linux /proc 或 Windows PEB）
	Env         string // 环境变量（Linux /proc 或 Windows PEB，NUL 分隔）
}

// 过于通用的进程名：仅参与 go run 临时产物的名称匹配，避免误杀同名系统进程
var genericProcessNames = map[string]bool{
	"main": true, "go": true, "node": true, "python": true, "python3": true,
	"java": true, "bash": true, "sh": true, "zsh": true, "pwsh": true,
	"powershell": true, "explorer": true, "code": true, "git": true,
}

// peerAnchor 同工作区其他指令的锚点：该指令拉起的子进程（如 base-app 拉起 panel-app）
// 也属于当前指令可能的进程来源。managedPID 非 0 表示本实例 Runner 正在托管的进程；
// 否则回退到 peer.cmd.LastPID（同样经过 PID 复用校验）。
type peerAnchor struct {
	cmd        *LaunchCommand
	managedPID int
}

// discoverCommandProcesses 扫描系统进程表，找出属于该启动指令的进程。
// 不依赖持久化的 LastPID：手动启动、其他工具启动、启动器闪退遗留的进程都能识别。
// exclude 用于排除本实例 Runner 正在托管的 PID（由 Runner 自己负责停止）。
// peers 为同工作区其他指令的进程树锚点：其子进程只有命中本指令特征（同名可执行文件、
// 主目录/命令行/工作目录/启动器环境变量）才归入本指令，避免误杀兄弟应用。
// anchorPIDs 为额外可信锚点（如当前托管 PID），其子进程树也会被识别。
func discoverCommandProcesses(cmd *LaunchCommand, exclude map[int]bool, peers []peerAnchor, anchorPIDs ...int) []ProcessInfo {
	procs, err := listSystemProcesses()
	if err != nil {
		return nil
	}
	return discoverCommandProcessesFromProcs(cmd, procs, exclude, peers, anchorPIDs...)
}

// discoverCommandProcessesFromProcs 是 discoverCommandProcesses 的纯函数版本，便于单测。
func discoverCommandProcessesFromProcs(cmd *LaunchCommand, procs []systemProcess, exclude map[int]bool, peers []peerAnchor, anchorPIDs ...int) []ProcessInfo {
	names := commandProcessNames(cmd)
	self, _ := os.Executable()
	self = normPath(self)
	descendants := commandDescendantPIDs(cmd, procs, anchorPIDs)
	peerDescendants := peerDescendantPIDs(procs, peers)

	out := make([]ProcessInfo, 0, 4)
	for _, p := range procs {
		if p.PID <= 0 || p.PID == os.Getpid() || (exclude != nil && exclude[p.PID]) {
			continue
		}
		exe := normPath(p.Executable)
		if self != "" && exe != "" && exe == self {
			continue
		}
		reason := matchCommandProcess(cmd, names, p)
		if reason == "" && descendants[p.PID] {
			reason = "已记录进程的子进程树"
		}
		if reason == "" && peerDescendants[p.PID] && matchesPeerDescendant(cmd, names, p) {
			reason = "同工作区托管进程的子进程树"
		}
		if reason == "" {
			continue
		}
		out = append(out, ProcessInfo{
			PID:         p.PID,
			Executable:  p.Executable,
			CommandLine: p.CommandLine,
			Reason:      reason,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].PID < out[j].PID })
	return out
}

// peerDescendantPIDs 计算同工作区其他指令锚点的后代集合。
// 锚点来源：当前托管 PID（可信），或无托管 PID 时的 peer.LastPID（校验 PID 复用）。
func peerDescendantPIDs(procs []systemProcess, peers []peerAnchor) map[int]bool {
	byPID := make(map[int]systemProcess, len(procs))
	for _, p := range procs {
		byPID[p.PID] = p
	}
	anchors := make(map[int]bool, len(peers)*2)
	for _, peer := range peers {
		if peer.managedPID > 0 {
			anchors[peer.managedPID] = true
		}
		if peer.cmd != nil && peer.cmd.LastPID > 0 {
			p, exists := byPID[peer.cmd.LastPID]
			if !exists || exeStem(normPath(p.Executable)) == "go" {
				anchors[peer.cmd.LastPID] = true
			}
		}
	}
	return descendantPIDsOf(procs, anchors)
}

// matchesPeerDescendant 仅在同工作区其他指令的子进程命中本指令特征时归入本指令。
// 典型场景：base-app 拉起 E:\FakeBinray\panel-app.exe，不在 panel-app 指令目录下，
// 但可执行文件名 panel-app 与指令名一致。
func matchesPeerDescendant(cmd *LaunchCommand, names map[string]bool, p systemProcess) bool {
	stem := exeStem(normPath(p.Executable))
	if stem != "" && names[stem] {
		return true
	}
	return matchCommandProcess(cmd, names, p) != ""
}

// commandDescendantPIDs 计算已记录进程（历史 LastPID / 当前托管 PID）的下级进程集合。
// LastPID 可能被系统复用：仅当该 PID 已不存在（父进程退出后子进程仍保留 PPID）
// 或仍是 go 工具进程时才作为锚点，避免误伤被复用 PID 的新进程树。
func commandDescendantPIDs(cmd *LaunchCommand, procs []systemProcess, extraAnchors []int) map[int]bool {
	byPID := make(map[int]systemProcess, len(procs))
	for _, p := range procs {
		byPID[p.PID] = p
	}
	anchors := make(map[int]bool, 2)
	if cmd != nil && cmd.LastPID > 0 {
		if p, exists := byPID[cmd.LastPID]; !exists || exeStem(normPath(p.Executable)) == "go" {
			anchors[cmd.LastPID] = true
		}
	}
	for _, pid := range extraAnchors {
		if pid > 0 {
			anchors[pid] = true
		}
	}
	if len(anchors) == 0 {
		return nil
	}
	return descendantPIDsOf(procs, anchors)
}

// descendantPIDsOf 计算给定锚点集合的全部后代 PID（不含锚点自身）。
func descendantPIDsOf(procs []systemProcess, anchors map[int]bool) map[int]bool {
	if len(anchors) == 0 {
		return nil
	}
	parents := make(map[int]int, len(procs))
	for _, p := range procs {
		if p.PID > 0 {
			parents[p.PID] = p.ParentPID
		}
	}
	want := make(map[int]bool, len(anchors)+4)
	for pid := range anchors {
		want[pid] = true
	}
	descendants := make(map[int]bool)
	for changed := true; changed; {
		changed = false
		for pid, ppid := range parents {
			if want[ppid] && !want[pid] {
				want[pid] = true
				descendants[pid] = true
				changed = true
			}
		}
	}
	return descendants
}

// matchCommandProcess 返回匹配原因；空字符串表示不属于该指令。
// 匹配策略从强到弱，避免仅凭进程名误杀无关进程。
func matchCommandProcess(cmd *LaunchCommand, names map[string]bool, p systemProcess) string {
	exe := normPath(p.Executable)
	mainDir := normPath(cmd.MainDir)
	workDir := normPath(effectiveWorkDir(cmd))
	moduleDir := normPath(cmd.ModuleDir)
	stem := exeStem(exe)

	// 1) 可执行文件就在应用目录内（./app、go build 产物等）
	if exe != "" && validAnchor(mainDir) && pathUnder(exe, mainDir) {
		return "可执行文件位于应用目录"
	}

	// 2) 名称匹配：仅限启动器临时构建、go run 临时构建、模块目录内的产物
	if exe != "" && stem != "" && names[stem] {
		switch {
		case isLauncherTemp(exe):
			if stem == strings.ToLower(strings.TrimSpace(cmd.ID)) {
				return "启动器临时构建产物"
			}
		case isGoBuildTemp(exe):
			return "go run 临时构建产物"
		case validAnchor(moduleDir) && pathUnder(exe, moduleDir):
			return "模块目录内同名可执行文件"
		}
	}

	// 3) 命令行显式引用应用目录 / main 文件（Linux/macOS 可取到命令行）
	if cl := p.CommandLine; cl != "" {
		normCl := normText(cl)
		if validAnchor(mainDir) && containsPath(normCl, mainDir) {
			return "命令行引用应用目录"
		}
		if mainFile := normPath(cmd.MainFile); validAnchor(mainFile) && containsPath(normCl, mainFile) {
			return "命令行引用 main 文件"
		}
	}

	// 4) 工作目录与应用目录 / 配置的运行目录一致，且是 go 工具、同名进程或 go run 临时构建产物
	if p.Cwd != "" && ((validAnchor(mainDir) && normPath(p.Cwd) == mainDir) || (validAnchor(workDir) && normPath(p.Cwd) == workDir)) {
		if isGoTool(stem) || names[stem] || isGoBuildTemp(exe) {
			return "工作目录与应用目录或运行目录一致"
		}
	}

	// 5) 启动器注入的环境变量标记（Linux /proc/<pid>/environ）
	if envMarked(p.Env, "GOLAUNCHER_APP_DIR", mainDir) {
		return "启动器注入的环境变量标记"
	}
	return ""
}

// commandProcessNames 构建可执行文件基名候选集（不含扩展名）
func commandProcessNames(cmd *LaunchCommand) map[string]bool {
	set := make(map[string]bool, 4)
	add := func(p string) {
		b := exeStem(p)
		if b == "" || b == "." || genericProcessNames[b] {
			return
		}
		set[b] = true
	}
	add(cmd.MainDir)
	add(cmd.ModuleDir)
	add(cmd.ModulePath)
	// 启动器 build 模式的产物：<temp>/go-launcher/<commandID>.exe
	if id := strings.ToLower(strings.TrimSpace(cmd.ID)); id != "" {
		set[id] = true
	}
	return set
}

func exeStem(p string) string {
	if p == "" {
		return ""
	}
	b := filepath.Base(normPath(p))
	return strings.TrimSuffix(b, ".exe")
}

func isGoTool(stem string) bool {
	return stem == "go"
}

func isGoBuildTemp(exe string) bool {
	e := normPath(exe)
	return strings.Contains(e, "\\go-build") || strings.Contains(e, "/go-build")
}

func isLauncherTemp(exe string) bool {
	base := normPath(filepath.Join(os.TempDir(), "go-launcher"))
	return validAnchor(base) && pathUnder(exe, base)
}

// validAnchor 过滤空路径、根目录、盘符根，避免前缀匹配命中整个系统
func validAnchor(p string) bool {
	if p == "" || p == "." {
		return false
	}
	if p == string(os.PathSeparator) {
		return false
	}
	if runtime.GOOS == "windows" && len(p) == 3 && p[1] == ':' && (p[2] == '\\' || p[2] == '/') {
		return false
	}
	if mainDirDepth(p) < 1 {
		return false
	}
	return true
}

func mainDirDepth(p string) int {
	clean := strings.Trim(p, `\/`)
	if clean == "" {
		return 0
	}
	return len(strings.FieldsFunc(clean, func(r rune) bool { return r == '\\' || r == '/' }))
}

func normPath(p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return ""
	}
	p = filepath.Clean(p)
	if runtime.GOOS == "windows" {
		p = strings.ReplaceAll(p, "/", "\\")
		p = strings.ToLower(p)
	}
	return p
}

func normText(s string) string {
	s = strings.TrimSpace(s)
	if runtime.GOOS == "windows" {
		s = strings.ReplaceAll(s, "/", "\\")
		s = strings.ToLower(s)
	}
	return s
}

func pathUnder(child, parent string) bool {
	c, p := normPath(child), normPath(parent)
	if c == "" || p == "" {
		return false
	}
	if c == p {
		return true
	}
	sep := "/"
	if runtime.GOOS == "windows" {
		sep = `\`
	}
	return strings.HasPrefix(c, p+sep)
}

// containsPath 判断命令行文本中是否出现指定绝对路径（带边界，避免 app 命中 app2）
func containsPath(haystack, path string) bool {
	if haystack == "" || path == "" {
		return false
	}
	h, p := normText(haystack), normPath(path)
	for start := 0; start <= len(h)-len(p); {
		i := strings.Index(h[start:], p)
		if i < 0 {
			return false
		}
		i += start
		end := i + len(p)
		if end == len(h) || isPathBoundary(h[end]) {
			return true
		}
		start = end
	}
	return false
}

func isPathBoundary(c byte) bool {
	switch c {
	case ' ', '\t', '\n', '\r', '"', '\'', '\\', '/', ':', '=', ';', ',', ')', '(':
		return true
	}
	return false
}

func envMarked(env, key, want string) bool {
	if env == "" || want == "" {
		return false
	}
	prefix := key + "="
	for _, kv := range strings.Split(env, "\x00") {
		if strings.HasPrefix(kv, prefix) {
			if normPath(strings.TrimPrefix(kv, prefix)) == normPath(want) {
				return true
			}
		}
	}
	return false
}
