//go:build windows

package main

import (
	"bufio"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"golang.org/x/sys/windows"
)

// 本文件实现 Windows 侧的 PTY：不直接调用 kernel32 的 CreatePseudoConsole
// （其内部拉起的系统 conhost 在部分 Windows 版本上存在数据通路故障，实测子进程
// 以 0xC0000142 秒退或静默无输出），而是启动 Node sidecar（ptyagent/agent.js），
// 由 VS Code 同款组件 node-pty（conpty.node + conpty.dll + OpenConsole.exe，
// 均来自 MIT 开源的 microsoft/terminal 与 node-pty 项目）创建伪终端并交换数据。
//
// 进程关系：my-go-launcher → node(agent) → OpenConsole + shell；
// 数据：shell ↔ OpenConsole ↔ 命名管道 ↔ agent ↔（JSON Lines over stdio）↔ Go。
//
// sidecarProc 以 ptyProc 接口接入 shell.go，对上层完全透明。

type sidecarProc struct {
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	stdinMu sync.Mutex
	pid    int // node sidecar PID（taskkill /T 可覆盖 OpenConsole 与 shell）

	mu       sync.Mutex
	pending  []byte // 已解码待读取的输出
	exitCode int32
	gotExit  bool
	shellPid int

	started   chan struct{}
	startOnce sync.Once
	startErr  string
	errCh     chan string
	finished  chan struct{} // stdout EOF（readLoop 结束）

	closeOnce sync.Once
	closeErr  error
}

// spawnPty 通过 node-pty sidecar 启动伪终端会话（Windows 实现）
func spawnPty(dir, shellPath string, args []string, env []string, cols, rows uint16) (ptyProc, error) {
	nodePath, err := exec.LookPath("node")
	if err != nil {
		return nil, fmt.Errorf("终端功能需要 Node.js 运行环境（未在 PATH 中找到 node）: %w", err)
	}
	agentDir, err := ptyAgentDir()
	if err != nil {
		return nil, err
	}

	cmd := exec.Command(nodePath, filepath.Join(agentDir, "agent.js"))
	cmd.Dir = agentDir
	cmd.Env = env
	hideWindow(cmd)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, fmt.Errorf("创建 sidecar stdin 失败: %w", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return nil, fmt.Errorf("创建 sidecar stdout 失败: %w", err)
	}
	cmd.Stderr = io.Discard // agent 的错误经事件通道上报
	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		return nil, fmt.Errorf("启动终端代理失败: %w", err)
	}
	postStartProcess(cmd)

	p := &sidecarProc{
		cmd:      cmd,
		stdin:    stdin,
		pid:      cmd.Process.Pid,
		started:  make(chan struct{}),
		errCh:    make(chan string, 1),
		finished: make(chan struct{}),
		exitCode: -1,
	}
	go p.readLoop(stdout)

	// 通知 agent 拉起 shell（cmdline 必须为绝对路径且首段为 shell 可执行文件——
	// OpenConsole 路径下 lpApplicationName 为 NULL，全靠 cmdline 解析）
	fullArgs := append([]string{shellPath}, args...)
	startLine, _ := json.Marshal(map[string]any{
		"op":      "start",
		"file":    shellPath,
		"cmdline": composeCmdline(fullArgs),
		"cwd":     dir,
		"env":     env,
		"cols":    cols,
		"rows":    rows,
	})
	if err := p.writeLine(startLine); err != nil {
		p.killTree()
		return nil, fmt.Errorf("向终端代理发送启动指令失败: %w", err)
	}

	select {
	case <-p.started:
	case msg := <-p.errCh:
		p.killTree()
		return nil, fmt.Errorf("终端代理启动失败: %s", msg)
	case <-time.After(15 * time.Second):
		p.killTree()
		return nil, fmt.Errorf("终端代理启动超时")
	}
	if p.startErr != "" {
		p.killTree()
		return nil, fmt.Errorf("终端代理启动失败: %s", p.startErr)
	}
	return p, nil
}

// composeCmdline 以 Windows 规则拼接命令行（与 windows.ComposeCommandLine 等价，
// 此处独立实现以免依赖 conpty 之外的 API 细节）
func composeCmdline(args []string) string {
	if len(args) == 0 {
		return ""
	}
	needsQuote := func(s string) bool {
		if s == "" {
			return true
		}
		return strings.ContainsAny(s, " \t\"")
	}
	var sb strings.Builder
	for i, a := range args {
		if i > 0 {
			sb.WriteByte(' ')
		}
		if !needsQuote(a) {
			sb.WriteString(a)
			continue
		}
		sb.WriteByte('"')
		var slashRun int
		for _, r := range a {
			switch r {
			case '\\':
				slashRun++
			case '"':
				for k := 0; k < slashRun*2+1; k++ {
					sb.WriteByte('\\')
				}
				slashRun = 0
				sb.WriteByte('"')
			default:
				for k := 0; k < slashRun; k++ {
					sb.WriteByte('\\')
				}
				slashRun = 0
				sb.WriteRune(r)
			}
		}
		for k := 0; k < slashRun*2; k++ {
			sb.WriteByte('\\')
		}
		sb.WriteByte('"')
	}
	return sb.String()
}

// ptyAgentDir 定位终端运行时目录（agent.js + conpty.node + conpty/）
func ptyAgentDir() (string, error) {
	var candidates []string
	if exe, err := os.Executable(); err == nil {
		candidates = append(candidates, filepath.Join(filepath.Dir(exe), "ptyagent"))
	}
	if wd, err := os.Getwd(); err == nil {
		candidates = append(candidates, filepath.Join(wd, "ptyagent"))
	}
	for _, c := range candidates {
		if fileExists(filepath.Join(c, "agent.js")) && fileExists(filepath.Join(c, "conpty.node")) {
			return c, nil
		}
	}
	return "", fmt.Errorf("未找到终端运行时目录 ptyagent（需包含 agent.js 与 conpty.node）")
}

func (p *sidecarProc) writeLine(line []byte) error {
	p.stdinMu.Lock()
	defer p.stdinMu.Unlock()
	_, err := p.stdin.Write(append(line, '\n'))
	return err
}

// readLoop 解析 agent 的 JSON Lines 事件流
func (p *sidecarProc) readLoop(r io.Reader) {
	defer close(p.finished)
	br := bufio.NewReaderSize(r, 64*1024)
	for {
		line, err := br.ReadBytes('\n')
		if len(line) > 0 {
			p.handleLine(line)
		}
		if err != nil {
			return
		}
	}
}

func (p *sidecarProc) handleLine(line []byte) {
	line = trimLineEnd(line)
	if len(line) == 0 {
		return
	}
	var ev struct {
		Ev  string `json:"ev"`
		D   string `json:"d"`
		Pid int    `json:"pid"`
		Code *int  `json:"code"`
		Msg string `json:"msg"`
	}
	if json.Unmarshal(line, &ev) != nil {
		return
	}
	switch ev.Ev {
	case "out":
		data, err := base64.StdEncoding.DecodeString(ev.D)
		if err != nil {
			return
		}
		p.mu.Lock()
		p.pending = append(p.pending, data...)
		p.mu.Unlock()
	case "started":
		p.mu.Lock()
		if ev.Pid > 0 {
			p.shellPid = ev.Pid
		}
		p.mu.Unlock()
		p.startOnce.Do(func() { close(p.started) })
	case "exit":
		code := -1
		if ev.Code != nil {
			code = *ev.Code
		}
		p.mu.Lock()
		p.exitCode = int32(code)
		p.gotExit = true
		p.mu.Unlock()
	case "error":
		p.mu.Lock()
		startedFired := p.startedFiredLocked()
		if !startedFired {
			p.startErr = ev.Msg
			select {
			case p.errCh <- ev.Msg:
			default:
			}
			p.mu.Unlock()
			return
		}
		p.mu.Unlock()
		// 运行期错误：作为输出文本呈现给用户
		p.pending = append(p.pending, []byte("\r\n\x1b[31m[终端代理] "+ev.Msg+"\x1b[0m\r\n")...)
	}
}

func (p *sidecarProc) startedFiredLocked() bool {
	select {
	case <-p.started:
		return true
	default:
		return false
	}
}

func fileExists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && !st.IsDir()
}

func trimLineEnd(line []byte) []byte {
	for len(line) > 0 && (line[len(line)-1] == '\n' || line[len(line)-1] == '\r') {
		line = line[:len(line)-1]
	}
	return line
}

// Read 读取终端输出（内部把 agent 事件流解码为原始字节）
func (p *sidecarProc) Read(dst []byte) (int, error) {
	for {
		p.mu.Lock()
		if len(p.pending) > 0 {
			n := copy(dst, p.pending)
			p.pending = p.pending[n:]
			p.mu.Unlock()
			return n, nil
		}
		p.mu.Unlock()
		select {
		case <-p.finished:
			p.mu.Lock()
			if len(p.pending) == 0 {
				p.mu.Unlock()
				return 0, io.EOF
			}
			n := copy(dst, p.pending)
			p.pending = p.pending[n:]
			p.mu.Unlock()
			return n, nil
		default:
			time.Sleep(2 * time.Millisecond) // 轻量轮询：事件流由 readLoop 持续填充
		}
	}
}

// Write 写入按键流（base64 后经 JSON Lines 转发 agent）
func (p *sidecarProc) Write(b []byte) (int, error) {
	line, err := json.Marshal(map[string]string{"op": "write", "d": b64Encode(b)})
	if err != nil {
		return 0, err
	}
	if err := p.writeLine(line); err != nil {
		return 0, err
	}
	return len(b), nil
}

// Resize 同步终端尺寸
func (p *sidecarProc) Resize(cols, rows uint16) error {
	line, err := json.Marshal(map[string]any{"op": "resize", "cols": cols, "rows": rows})
	if err != nil {
		return err
	}
	return p.writeLine(line)
}

// Wait 阻塞至 shell 退出，返回退出码
func (p *sidecarProc) Wait() int {
	<-p.finished
	_ = p.cmd.Wait()
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.gotExit {
		return int(p.exitCode)
	}
	if p.cmd.ProcessState != nil {
		return p.cmd.ProcessState.ExitCode()
	}
	return -1
}

// Kill 强杀 sidecar 整树（node + OpenConsole + shell）
func (p *sidecarProc) killTree() {
	_ = forceKillProcess(p.pid)
}

// Close 关闭 sidecar stdin（agent 清理后自行退出）
func (p *sidecarProc) Close() error {
	p.closeOnce.Do(func() {
		p.closeErr = p.stdin.Close()
	})
	return p.closeErr
}

func (p *sidecarProc) Pid() int { return p.pid }

var _ = windows.UTF16PtrFromString // 保持 x/sys 引用（hideWindow/作业对象在 proc_windows.go）
