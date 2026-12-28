package main

// ptyProc 平台无关的伪终端会话抽象。
//
// Windows 由 ConPTY 实现（pty_windows.go），Unix 由 POSIX PTY 实现（pty_unix.go）。
// 会话数据为原始字节流：子进程运行在真终端上，回显、行编辑、颜色、全屏程序
// 的 VT 序列均由子进程/行规程产生，后端不做解码、不做行拆分，
// 前端 xterm.js 直接渲染字节流。
type ptyProc interface {
	// Read 读取终端输出（原始字节，含 VT 转义序列）
	Read(p []byte) (int, error)
	// Write 写入终端输入（按键字节，含控制字符与转义序列）
	Write(p []byte) (int, error)
	// Resize 同步终端尺寸到伪终端（子进程经 SIGWINCH / 控制台事件感知）
	Resize(cols, rows uint16) error
	// Wait 阻塞等待子进程退出，返回退出码
	Wait() int
	// Close 关闭伪终端与关联管道（须在子进程退出后调用；随后输出读端 EOF）
	Close() error
	// Pid 返回 shell 子进程 PID（整树终止用）
	Pid() int
}
