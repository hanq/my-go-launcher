//go:build !windows

package main

import (
	"fmt"
	"os"
	"os/exec"
	"sync"

	"github.com/creack/pty"
)

// unixPtyProc 基于 POSIX PTY 的伪终端会话（Linux / macOS / BSD / Solaris）。
// creack/pty 的 StartWithSize 为子进程设置 Setsid + Setctty，使其真正接管
// 控制终端：Ctrl+C 由行规程转为 SIGINT，TUI 程序（vim/less/top）可用；
// 尺寸变化经 TIOCSWINSZ 同步，内核自动向前台进程组发 SIGWINCH。
type unixPtyProc struct {
	cmd *exec.Cmd
	tty *os.File // master 侧：读输出 / 写输入

	closeOnce sync.Once
	closeErr  error
}

// spawnPty 在 dir 中以 PTY 方式启动 shell（Unix 实现）
func spawnPty(dir, shellPath string, args []string, env []string, cols, rows uint16) (ptyProc, error) {
	if cols < 20 {
		cols = 20
	}
	if rows < 5 {
		rows = 5
	}
	cmd := exec.Command(shellPath, args...)
	cmd.Dir = dir
	cmd.Env = env
	tty, err := pty.StartWithSize(cmd, &pty.Winsize{Cols: cols, Rows: rows})
	if err != nil {
		return nil, fmt.Errorf("启动 shell 失败: %w", err)
	}
	return &unixPtyProc{cmd: cmd, tty: tty}, nil
}

func (p *unixPtyProc) Read(b []byte) (int, error) { return p.tty.Read(b) }

func (p *unixPtyProc) Write(b []byte) (int, error) { return p.tty.Write(b) }

func (p *unixPtyProc) Resize(cols, rows uint16) error {
	return pty.Setsize(p.tty, &pty.Winsize{Cols: cols, Rows: rows})
}

// Wait 阻塞等待子进程退出并返回退出码
func (p *unixPtyProc) Wait() int {
	err := p.cmd.Wait()
	if err == nil {
		return 0
	}
	if ee, ok := err.(*exec.ExitError); ok {
		return ee.ExitCode()
	}
	return -1
}

// Close 关闭 master：子进程会话脱离控制终端（SIGHUP），输出读端随即 EOF（幂等）
func (p *unixPtyProc) Close() error {
	p.closeOnce.Do(func() {
		p.closeErr = p.tty.Close()
	})
	return p.closeErr
}

func (p *unixPtyProc) Pid() int { return p.cmd.Process.Pid }
