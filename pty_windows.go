//go:build windows

package main

import (
	"fmt"
	"os"
	"strings"
	"sync"
	"syscall"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
)

// conPtyProc 基于 Windows ConPTY 的伪终端会话（Windows 10 1809+）。
//
// 按微软 ConPTY 官方模型搭建：
//   - 输入管道（inRead → ConPTY）：宿主写入按键字节，ConPTY 翻译为控制台输入记录；
//     Ctrl+C（0x03）由 ConPTY 转为控制台事件，VT 输入序列（方向键等）同样被解析
//   - 输出管道（outWrite ← ConPTY）：ConPTY 把子进程的屏幕缓冲差分为 VT 序列，
//     宿主读到的即 xterm.js 可直接渲染的字节流
//   - 子进程经 STARTUPINFOEX 的 PSEUDOCONSOLE 属性挂到伪终端，无控制台窗口
//
// 与 go-pty（aymanbagabas/go-pty）实测对齐的三处关键写法（缺一即可能触发子进程
// 0xC0000142 DLL 初始化失败，本机实测复现）：
//   1. STARTUPINFO.Flags 置 STARTF_USESTDHANDLES（不提供具体句柄）
//   2. CreateProcess 传入带 InheritHandle=1 的进程/线程 SecurityAttributes
//      （bInheritHandles 仍为 false，句柄经伪控制台属性传递）
//   3. 进程属性列表存活到子进程退出（Wait 后 Delete），而非 CreateProcess 返回即删
//
// 编码：ConPTY 按子进程控制台代码页解码输出并统一以 UTF-8 发出 VT 序列，
// 启动参数已通过 chcp 65001 / PowerShell 编码预设归一为 UTF-8。
type conPtyProc struct {
	hPc     windows.Handle
	inWrite *os.File // 宿主 → ConPTY 输入
	outRead *os.File // ConPTY 输出 → 宿主

	proc  windows.Handle
	pid   int
	attrs *windows.ProcThreadAttributeListContainer

	attrsDeleted bool
	closeOnce    sync.Once
	closeErr     error
}

// spawnPty 在 dir 中以 ConPTY 方式启动 shell（Windows 实现）
func spawnPty(dir, shellPath string, args []string, env []string, cols, rows uint16) (ptyProc, error) {
	if cols < 20 {
		cols = 20
	}
	if rows < 5 {
		rows = 5
	}

	// 与 ConPTY 通信的两对同步管道（ConPTY 不要求 OVERLAPPED，同步管道即可）
	inRead, inWrite, err := os.Pipe()
	if err != nil {
		return nil, fmt.Errorf("创建输入管道失败: %w", err)
	}
	outRead, outWrite, err := os.Pipe()
	if err != nil {
		_ = inRead.Close()
		_ = inWrite.Close()
		return nil, fmt.Errorf("创建输出管道失败: %w", err)
	}

	var hPc windows.Handle
	if err := windows.CreatePseudoConsole(
		windows.Coord{X: int16(cols), Y: int16(rows)},
		windows.Handle(inRead.Fd()),
		windows.Handle(outWrite.Fd()),
		0,
		&hPc,
	); err != nil {
		_ = inRead.Close()
		_ = inWrite.Close()
		_ = outRead.Close()
		_ = outWrite.Close()
		return nil, fmt.Errorf("创建 ConPTY 失败: %w", err)
	}
	// 两个读/写端已由 ConPTY 持有副本，宿主侧立即关闭，避免句柄泄漏
	// （先关输出写端、再关输入读端，与 go-pty 顺序一致）
	_ = outWrite.Close()
	_ = inRead.Close()

	attrs, err := windows.NewProcThreadAttributeList(1)
	if err != nil {
		windows.ClosePseudoConsole(hPc)
		_ = inWrite.Close()
		_ = outRead.Close()
		return nil, fmt.Errorf("初始化进程属性列表失败: %w", err)
	}
	created := false
	p := &conPtyProc{hPc: hPc, inWrite: inWrite, outRead: outRead, attrs: attrs}
	defer func() {
		// 失败路径：立即回收；成功路径：属性列表跟随会话存活至 Wait（见 Wait/Close）
		if !created {
			p.deleteAttrs()
			windows.ClosePseudoConsole(hPc)
			_ = inWrite.Close()
			_ = outRead.Close()
		}
	}()

	if err := attrs.Update(
		windows.PROC_THREAD_ATTRIBUTE_PSEUDOCONSOLE,
		unsafe.Pointer(&p.hPc),
		unsafe.Sizeof(p.hPc),
	); err != nil {
		return nil, fmt.Errorf("设置 PSEUDOCONSOLE 属性失败: %w", err)
	}

	argv0, err := windows.UTF16PtrFromString(shellPath)
	if err != nil {
		return nil, fmt.Errorf("非法 shell 路径: %w", err)
	}
	cmdline, err := windows.UTF16PtrFromString(windows.ComposeCommandLine(args))
	if err != nil {
		return nil, fmt.Errorf("非法命令行: %w", err)
	}
	var dirp *uint16
	if dir != "" {
		if dirp, err = windows.UTF16PtrFromString(dir); err != nil {
			return nil, fmt.Errorf("非法工作目录: %w", err)
		}
	}

	siEx := &windows.StartupInfoEx{}
	siEx.Cb = uint32(unsafe.Sizeof(*siEx))
	siEx.Flags = windows.STARTF_USESTDHANDLES
	siEx.ProcThreadAttributeList = attrs.List()

	// 带 InheritHandle 标志的安全属性（bInheritHandles=false 时仅作元数据传递）；
	// 实测缺失会导致部分场景下子进程 0xC0000142
	var zeroSec windows.SecurityAttributes
	sec := &windows.SecurityAttributes{Length: uint32(unsafe.Sizeof(zeroSec)), InheritHandle: 1}

	var pi windows.ProcessInformation
	if err := windows.CreateProcess(
		argv0,
		cmdline,
		sec,
		sec,
		false, // 句柄经 PSEUDOCONSOLE 属性传递，无需继承
		windows.CREATE_UNICODE_ENVIRONMENT|windows.EXTENDED_STARTUPINFO_PRESENT,
		envBlockUTF16(env),
		dirp,
		&siEx.StartupInfo,
		&pi,
	); err != nil {
		return nil, fmt.Errorf("启动 shell 失败: %w", err)
	}
	created = true

	// 与启动器拉起的应用同策略：挂入 KILL_ON_JOB_CLOSE 作业，启动器异常退出时整树清理
	assignProcessToJob(childJobHandle(), int(pi.ProcessId))
	// 线程句柄用完即关；进程句柄留给 Wait
	_ = windows.CloseHandle(pi.Thread)

	p.proc = pi.Process
	p.pid = int(pi.ProcessId)
	return p, nil
}

// deleteAttrs 释放进程属性列表（幂等）
func (p *conPtyProc) deleteAttrs() {
	if p.attrs != nil && !p.attrsDeleted {
		p.attrs.Delete()
		p.attrsDeleted = true
	}
}

// envBlockUTF16 将 env 组装为 CreateProcess 所需的 UTF-16 环境块
// （每项 NUL 结尾，末尾再补一个 NUL；键名按 Windows 习惯做大小写不敏感去重，后者覆盖前者）。
// env 为空时回退到当前进程环境——实测传 NULL 环境块会在部分场景触发子进程初始化失败。
func envBlockUTF16(env []string) *uint16 {
	if len(env) == 0 {
		env = os.Environ()
		if len(env) == 0 {
			return nil
		}
	}
	seen := make(map[string]int, len(env))
	dedup := make([]string, 0, len(env))
	for _, kv := range env {
		key := kv
		if eq := strings.IndexByte(kv, '='); eq >= 0 {
			key = kv[:eq]
		}
		lk := strings.ToLower(key)
		if idx, ok := seen[lk]; ok {
			dedup[idx] = kv
			continue
		}
		seen[lk] = len(dedup)
		dedup = append(dedup, kv)
	}
	var block []uint16
	for _, kv := range dedup {
		block = append(block, utf16.Encode([]rune(kv))...)
		block = append(block, 0)
	}
	block = append(block, 0)
	return &block[0]
}

func (p *conPtyProc) Read(b []byte) (int, error) { return p.outRead.Read(b) }

func (p *conPtyProc) Write(b []byte) (int, error) { return p.inWrite.Write(b) }

func (p *conPtyProc) Resize(cols, rows uint16) error {
	if cols < 20 {
		cols = 20
	}
	if rows < 5 {
		rows = 5
	}
	return windows.ResizePseudoConsole(p.hPc, windows.Coord{X: int16(cols), Y: int16(rows)})
}

// Wait 阻塞等待子进程退出并返回退出码；返回后释放进程属性列表
func (p *conPtyProc) Wait() int {
	if _, err := windows.WaitForSingleObject(p.proc, syscall.INFINITE); err != nil {
		p.deleteAttrs()
		return -1
	}
	var code uint32
	if err := windows.GetExitCodeProcess(p.proc, &code); err != nil {
		p.deleteAttrs()
		return -1
	}
	_ = windows.CloseHandle(p.proc)
	p.proc = 0
	p.deleteAttrs()
	return int(int32(code))
}

// Close 关闭伪终端与管道（幂等）。必须在子进程退出后调用：
// ConPTY 句柄关闭后输出管道随即 EOF，读取泵自然结束。
func (p *conPtyProc) Close() error {
	p.closeOnce.Do(func() {
		windows.ClosePseudoConsole(p.hPc)
		p.closeErr = p.inWrite.Close()
		_ = p.outRead.Close()
		if p.proc != 0 {
			_ = windows.CloseHandle(p.proc)
			p.proc = 0
		}
		p.deleteAttrs()
	})
	return p.closeErr
}

func (p *conPtyProc) Pid() int { return p.pid }
