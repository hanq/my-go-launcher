package main

import (
	"encoding/base64"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

// ───────────────────────── 终端会话（交互 Shell · PTY 驱动） ─────────────────────────
//
// 每个启动指令可开启一个交互式 Shell 会话，运行在真实伪终端（PTY）上：
//   - Windows 使用 ConPTY（pty_windows.go），Unix 使用 POSIX PTY（pty_unix.go）
//   - 子进程在真终端下运行：行编辑、回显、Tab 补全、历史（↑/↓）、Ctrl+C 中断
//     与全屏程序（vim/less/top）均由 shell 与终端行规程原生提供
//   - 后端只做字节透传：前端按键流（base64）写入 PTY，输出按字节块实时推送
//     （shell:out 事件，dataB64），并保留环形缓冲供重新挂载回放
//   - 会话按启动指令维度常驻（切换页签/模块后回放不丢失），环境变量按工作区注入
//
// 已知边界：
//   - 终端内输入的行不再经过后端，工作区历史指令不再新增记录（存量历史与收藏仍可用）
//   - 后端无法感知 shell 内是否有命令在执行，退出保护仅覆盖启动器拉起的应用进程

const (
	shellBufMax     = 256 * 1024 // 输出回放缓冲上限（字节）
	shellWriteLimit = 256 * 1024 // 单次写入 PTY 的长度上限
)

// ShellSessionInfo 会话信息（前端展示 / 状态管理用）
type ShellSessionInfo struct {
	ID          string `json:"id"`
	WorkspaceID string `json:"workspaceId"`
	CommandID   string `json:"commandId"`
	Dir         string `json:"dir"`
	Shell       string `json:"shell"` // powershell | cmd | bash | zsh | sh | fish
	StartedAt   int64  `json:"startedAt"`
}

// shellOutEvent 输出事件（原始字节块 base64；含 VT 转义序列，由前端 xterm.js 渲染）
type shellOutEvent struct {
	CommandID string `json:"commandId"`
	DataB64   string `json:"dataB64"`
}

// shellExitEvent 会话退出事件（带会话 ID，前端用于忽略被重启替换的旧会话）
type shellExitEvent struct {
	CommandID string `json:"commandId"`
	SessionID string `json:"sessionId"`
	Code      int    `json:"code"`
}

type shellSession struct {
	info ShellSessionInfo
	pty  ptyProc

	mu     sync.Mutex
	buf    []byte
	closed bool
	// 会话终端尺寸（重启时沿用上次尺寸）
	cols uint16
	rows uint16

	done    chan struct{}
	manager *ShellManager
}

// ShellManager 终端会话管理器：每个启动指令同时至多一个会话
type ShellManager struct {
	mu       sync.Mutex
	sessions map[string]*shellSession // key: commandID
	emit     func(event string, data any)
	// EnvProvider 由 App 注入：返回会话环境（系统环境 + 工作区/指令变量）
	EnvProvider func(workspaceID, commandID string) []string
}

func NewShellManager(emit func(event string, data any)) *ShellManager {
	return &ShellManager{
		sessions: map[string]*shellSession{},
		emit:     emit,
	}
}

func b64Encode(b []byte) string { return base64.StdEncoding.EncodeToString(b) }

func b64Decode(s string) ([]byte, error) { return base64.StdEncoding.DecodeString(s) }

func (m *ShellManager) emitOut(commandID string, data []byte) {
	if m.emit != nil && len(data) > 0 {
		m.emit("shell:out", shellOutEvent{CommandID: commandID, DataB64: b64Encode(data)})
	}
}

func (m *ShellManager) emitExit(commandID, sessionID string, code int) {
	if m.emit != nil {
		m.emit("shell:exit", shellExitEvent{CommandID: commandID, SessionID: sessionID, Code: code})
	}
}

// ───────────────────────── Shell 解析与启动参数 ─────────────────────────

// resolveShellDir 校验并规范化会话目录（统一转为绝对路径）
func resolveShellDir(dir string) (string, error) {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return "", fmt.Errorf("未指定会话目录")
	}
	st, err := os.Stat(dir)
	if err != nil || !st.IsDir() {
		return "", fmt.Errorf("目录不存在或不可访问: %s", dir)
	}
	if abs, err := filepath.Abs(dir); err == nil {
		dir = abs
	}
	return filepath.Clean(dir), nil
}

// pickShell 选择 Shell：Windows 优先 PowerShell，Unix 优先 $SHELL；返回 (路径, kind)
func pickShell() (string, string) {
	if runtime.GOOS == "windows" {
		if p, err := exec.LookPath("powershell.exe"); err == nil {
			return p, "powershell"
		}
		return "cmd.exe", "cmd"
	}
	if sh := strings.TrimSpace(os.Getenv("SHELL")); sh != "" {
		if st, err := os.Stat(sh); err == nil && !st.IsDir() {
			return sh, shellKindOf(sh)
		}
	}
	if p, err := exec.LookPath("bash"); err == nil {
		return p, "bash"
	}
	if p, err := exec.LookPath("sh"); err == nil {
		return p, "sh"
	}
	return "/bin/sh", "sh"
}

func shellKindOf(path string) string {
	base := strings.ToLower(filepath.Base(path))
	base = strings.TrimSuffix(base, ".exe")
	switch base {
	case "powershell", "pwsh", "cmd":
		return base
	case "bash", "zsh", "fish", "sh", "dash", "ksh":
		return base
	default:
		return "sh"
	}
}

// shellArgs 启动参数。PTY 模式下 shell 以交互方式运行：行编辑、提示符、补全由
// shell 原生提供（PowerShell 为 PSReadLine，Unix 为 readline/ZLE）。
// Windows 侧仅做编码归一：ConPTY 按控制台代码页解码子进程输出，统一 65001/UTF-8。
func shellArgs(kind string) []string {
	switch kind {
	case "powershell", "pwsh":
		// -NoExit -Command <预设>：执行编码预设后驻留交互。
		// 管道模式曾禁用 -NoExit 以避免命令回显；PTY 模式下回显由 shell 原生处理，不再冲突。
		return []string{"-NoLogo", "-NoProfile", "-ExecutionPolicy", "Bypass", "-NoExit", "-Command", shellPrelude(kind)}
	case "cmd":
		// /K 执行 chcp 后驻留；65001 保证中文输出经 ConPTY 以 UTF-8 到达
		return []string{"/K", "chcp 65001 >nul"}
	default:
		// bash/zsh/sh 等：交互式启动，无需参数
		return nil
	}
}

// shellPrelude PowerShell 编码预设（随 -Command 传入，输出归一为 UTF-8）
func shellPrelude(kind string) string {
	switch kind {
	case "powershell", "pwsh":
		return `$OutputEncoding=[Console]::OutputEncoding=[System.Text.UTF8Encoding]::new($false);` +
			`$PSDefaultParameterValues['Out-File:Encoding']='utf8'`
	default:
		return ""
	}
}

// cdCommand 切换目录的内建命令（会话内生效，不动已运行进程的 cwd）
func cdCommand(kind, dir string) string {
	switch kind {
	case "powershell", "pwsh":
		return "Set-Location -LiteralPath '" + strings.ReplaceAll(dir, "'", "''") + "'"
	case "cmd":
		return `cd /d "` + strings.ReplaceAll(dir, `"`, `""`) + `"`
	default:
		return "cd -- '" + strings.ReplaceAll(dir, "'", `'\''`) + "'"
	}
}

// ───────────────────────── 会话缓冲与输入 ─────────────────────────

func (s *shellSession) appendOut(data []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.buf = append(s.buf, data...)
	if len(s.buf) > shellBufMax {
		s.buf = append(s.buf[:0], s.buf[len(s.buf)-shellBufMax:]...)
	}
}

func (s *shellSession) snapshot() []byte {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]byte, len(s.buf))
	copy(out, s.buf)
	return out
}

// writeRaw 向 PTY 写入原始字节（按键流，含控制字符与转义序列）
func (s *shellSession) writeRaw(data []byte) error {
	s.mu.Lock()
	closed := s.closed
	s.mu.Unlock()
	if closed {
		return fmt.Errorf("会话已关闭")
	}
	if len(data) > shellWriteLimit {
		return fmt.Errorf("单次输入过长（>%dKB）", shellWriteLimit/1024)
	}
	_, err := s.pty.Write(data)
	return err
}

// writeLine 写入一行命令并回车（会话内建操作用，如切换目录）
func (s *shellSession) writeLine(line string) error {
	return s.writeRaw(append([]byte(line), '\r'))
}

// close 结束会话：整树强杀并等待退出；PTY 资源由 wait 协程在进程退出后关闭
func (s *shellSession) close(wait bool) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.closed = true
	pid := s.pty.Pid()
	s.mu.Unlock()

	_ = forceKillProcess(pid)
	if !wait {
		return
	}
	select {
	case <-s.done:
	case <-time.After(3 * time.Second):
	}
}

// wait 等待子进程退出，推送退出事件；随后关闭 PTY（输出管道 EOF，读取泵结束）
func (s *shellSession) wait() {
	code := s.pty.Wait()
	_ = s.pty.Close()
	close(s.done)

	m := s.manager
	m.mu.Lock()
	isCurrent := m.sessions[s.info.CommandID] == s
	if isCurrent {
		delete(m.sessions, s.info.CommandID)
	}
	m.mu.Unlock()

	// 已被新会话替换（重启场景）时，旧会话的退出提示不再推进当前视图
	if isCurrent {
		msg := fmt.Sprintf("\x1b[90m── 会话已退出 · code=%d ──\x1b[0m\r\n", code)
		s.appendOut([]byte(msg))
		m.emitOut(s.info.CommandID, []byte(msg))
	}
	m.emitExit(s.info.CommandID, s.info.ID, code)
}

// ───────────────────────── Manager 主流程 ─────────────────────────

// Open 打开（或复用）指令的终端会话；dir 为空时沿用现有会话；目录变化则重开。
// cols/rows 为前端 xterm 当前尺寸（复用会话时同步尺寸，新会话作为初始尺寸）。
func (m *ShellManager) Open(workspaceID, commandID, dir string, cols, rows uint16) (*ShellSessionInfo, error) {
	m.mu.Lock()
	s := m.sessions[commandID]
	m.mu.Unlock()
	if s != nil {
		req := strings.TrimSpace(dir)
		if req != "" {
			clean, err := resolveShellDir(req)
			if err != nil {
				return nil, err
			}
			if clean != s.info.Dir {
				return m.Restart(commandID, clean, cols, rows)
			}
		}
		if cols >= 20 && rows >= 5 {
			if err := m.Resize(commandID, cols, rows); err != nil {
				return nil, err
			}
		}
		info := s.info
		return &info, nil
	}
	return m.start(workspaceID, commandID, dir, cols, rows)
}

// start 在指定目录以 PTY 方式启动 Shell 会话
func (m *ShellManager) start(workspaceID, commandID, dir string, cols, rows uint16) (*ShellSessionInfo, error) {
	dir, err := resolveShellDir(dir)
	if err != nil {
		return nil, err
	}
	if cols < 20 {
		cols = 20
	}
	if rows < 5 {
		rows = 5
	}
	shellPath, kind := pickShell()

	env := os.Environ()
	if m.EnvProvider != nil {
		env = m.EnvProvider(workspaceID, commandID)
	}

	p, err := spawnPty(dir, shellPath, shellArgs(kind), env, cols, rows)
	if err != nil {
		return nil, err
	}

	s := &shellSession{
		info: ShellSessionInfo{
			ID:          newID(),
			WorkspaceID: workspaceID,
			CommandID:   commandID,
			Dir:         dir,
			Shell:       kind,
			StartedAt:   time.Now().UnixMilli(),
		},
		pty:     p,
		cols:    cols,
		rows:    rows,
		done:    make(chan struct{}),
		manager: m,
	}

	m.mu.Lock()
	m.sessions[commandID] = s
	m.mu.Unlock()

	banner := fmt.Sprintf("\x1b[90m── shell 会话 · %s · cwd: %s ──\x1b[0m\r\n", kind, dir)
	// 仅写入回放缓冲、不作为事件推送：前端在会话就绪后通过 GetShellBuffer 统一回放。
	// 若同时走事件推送，事件与调用结果/缓冲回放的到达顺序无保证，
	// 会出现「实时绘制 + 回放」各画一条，打开会话时显示两条横幅。
	s.appendOut([]byte(banner))

	go m.pump(commandID, s)
	go s.wait()

	info := s.info
	return &info, nil
}

// pump 读取 PTY 输出字节流：先入回放缓冲，再按块推送（base64）
func (m *ShellManager) pump(commandID string, s *shellSession) {
	buf := make([]byte, 8192)
	for {
		n, err := s.pty.Read(buf)
		if n > 0 {
			chunk := append([]byte(nil), buf[:n]...)
			s.appendOut(chunk)
			m.emitOut(commandID, chunk)
		}
		if err != nil {
			return
		}
	}
}

// Get 返回会话信息；无会话时返回 nil
func (m *ShellManager) Get(commandID string) *ShellSessionInfo {
	m.mu.Lock()
	defer m.mu.Unlock()
	if s := m.sessions[commandID]; s != nil {
		s.mu.Lock()
		info := s.info
		s.mu.Unlock()
		return &info
	}
	return nil
}

// Buffer 返回输出回放缓冲（原始字节流 base64）
func (m *ShellManager) Buffer(commandID string) string {
	m.mu.Lock()
	s := m.sessions[commandID]
	m.mu.Unlock()
	if s == nil {
		return ""
	}
	return b64Encode(s.snapshot())
}

// Write 向会话透传前端按键流（base64 编码）
func (m *ShellManager) Write(commandID string, dataB64 string) error {
	m.mu.Lock()
	s := m.sessions[commandID]
	m.mu.Unlock()
	if s == nil {
		return fmt.Errorf("终端会话未开启")
	}
	data, err := b64Decode(dataB64)
	if err != nil {
		return fmt.Errorf("非法输入数据: %w", err)
	}
	return s.writeRaw(data)
}

// Resize 同步会话终端尺寸（前端 xterm 自适应后调用）
func (m *ShellManager) Resize(commandID string, cols, rows uint16) error {
	m.mu.Lock()
	s := m.sessions[commandID]
	m.mu.Unlock()
	if s == nil {
		return fmt.Errorf("终端会话未开启")
	}
	if cols < 20 {
		cols = 20
	}
	if rows < 5 {
		rows = 5
	}
	s.mu.Lock()
	s.cols, s.rows = cols, rows
	s.mu.Unlock()
	return s.pty.Resize(cols, rows)
}

// Restart 重开会话（先杀旧会话整树）；dir 为空沿用原目录；cols/rows 为 0 时沿用上次尺寸
func (m *ShellManager) Restart(commandID, dir string, cols, rows uint16) (*ShellSessionInfo, error) {
	m.mu.Lock()
	s := m.sessions[commandID]
	m.mu.Unlock()
	if s == nil {
		return nil, fmt.Errorf("终端会话未开启")
	}
	wsID := s.info.WorkspaceID
	if strings.TrimSpace(dir) == "" {
		dir = s.info.Dir
	}
	if cols < 20 || rows < 5 {
		s.mu.Lock()
		cols, rows = s.cols, s.rows
		s.mu.Unlock()
	}
	s.close(true)
	return m.start(wsID, commandID, dir, cols, rows)
}

// SwitchDir 会话内切换工作目录（写入 cd 命令，输出目录变更提示）
func (m *ShellManager) SwitchDir(commandID, dir string) (*ShellSessionInfo, error) {
	m.mu.Lock()
	s := m.sessions[commandID]
	m.mu.Unlock()
	if s == nil {
		return nil, fmt.Errorf("终端会话未开启")
	}
	clean, err := resolveShellDir(dir)
	if err != nil {
		return nil, err
	}
	if clean == s.info.Dir {
		info := s.info
		return &info, nil
	}
	if err := s.writeLine(cdCommand(s.info.Shell, clean)); err != nil {
		return nil, err
	}
	s.mu.Lock()
	s.info.Dir = clean
	info := s.info
	s.mu.Unlock()

	msg := fmt.Sprintf("\x1b[90m── cwd → %s ──\x1b[0m\r\n", clean)
	s.appendOut([]byte(msg))
	m.emitOut(commandID, []byte(msg))
	return &info, nil
}

// Close 关闭并移除会话
func (m *ShellManager) Close(commandID string) error {
	m.mu.Lock()
	s := m.sessions[commandID]
	m.mu.Unlock()
	if s == nil {
		return fmt.Errorf("终端会话未开启")
	}
	s.close(true)
	return nil
}

// CloseAll 结束全部会话（退出时调用，不等待）
func (m *ShellManager) CloseAll() {
	m.mu.Lock()
	list := make([]*shellSession, 0, len(m.sessions))
	for _, s := range m.sessions {
		list = append(list, s)
	}
	m.mu.Unlock()
	for _, s := range list {
		s.close(false)
	}
}

// ───────────────────────── App 绑定方法（Wails） ─────────────────────────

// OpenShellSession 打开（或复用）某启动指令的终端会话；cols/rows 为初始终端尺寸
func (a *App) OpenShellSession(workspaceID, commandID, dir string, cols, rows uint16) (*ShellSessionInfo, error) {
	if _, cmd := a.store.FindCommand(commandID); cmd == nil {
		return nil, fmt.Errorf("启动指令不存在")
	}
	return a.shell.Open(workspaceID, commandID, dir, cols, rows)
}

// GetShellSession 查询会话；未开启时返回 null
func (a *App) GetShellSession(commandID string) (*ShellSessionInfo, error) {
	return a.shell.Get(commandID), nil
}

// CloseShellSession 关闭会话（整树终止）
func (a *App) CloseShellSession(commandID string) error {
	return a.shell.Close(commandID)
}

// RestartShellSession 重开会话（dir 为空沿用原目录；尺寸沿用上次）
func (a *App) RestartShellSession(commandID, dir string) (*ShellSessionInfo, error) {
	return a.shell.Restart(commandID, dir, 0, 0)
}

// SwitchShellDir 会话内切换工作目录
func (a *App) SwitchShellDir(commandID, dir string) (*ShellSessionInfo, error) {
	return a.shell.SwitchDir(commandID, dir)
}

// ResizeShellSession 同步终端尺寸（前端 xterm fit 后调用）
func (a *App) ResizeShellSession(commandID string, cols, rows uint16) error {
	return a.shell.Resize(commandID, cols, rows)
}

// WriteShellRaw 向会话透传前端按键流（base64 编码，含控制字符与转义序列）
func (a *App) WriteShellRaw(commandID, dataB64 string) error {
	return a.shell.Write(commandID, dataB64)
}

// GetShellBuffer 获取会话输出回放缓冲（原始字节流 base64，重新挂载时一次性回放）
func (a *App) GetShellBuffer(commandID string) (string, error) {
	return a.shell.Buffer(commandID), nil
}

// GetShellHistory 工作区历史指令（时间序；PTY 模式下仅存量记录，不再新增）
func (a *App) GetShellHistory(workspaceID string) ([]string, error) {
	if ws := a.store.Get(workspaceID); ws != nil {
		return ws.ShellHistory, nil
	}
	return []string{}, fmt.Errorf("工作区不存在")
}

// ClearShellHistory 清空历史，返回空列表
func (a *App) ClearShellHistory(workspaceID string) ([]string, error) {
	return a.store.ClearShellHistory(workspaceID), nil
}

// GetShellFavorites 工作区收藏指令
func (a *App) GetShellFavorites(workspaceID string) ([]string, error) {
	if ws := a.store.Get(workspaceID); ws != nil {
		return ws.ShellFavorites, nil
	}
	return []string{}, fmt.Errorf("工作区不存在")
}

// SetShellFavorite 收藏 / 取消收藏，返回更新后的收藏列表
func (a *App) SetShellFavorite(workspaceID, line string, on bool) ([]string, error) {
	return a.store.SetShellFavorite(workspaceID, line, on), nil
}

// shellEnv 会话环境：系统环境 + 内置会话变量 + 工作区/指令变量
func (a *App) shellEnv(_, commandID string) []string {
	ws, cmd := a.store.FindCommand(commandID)
	if ws == nil {
		return os.Environ()
	}
	return a.buildEnv(ws, cmd)
}
