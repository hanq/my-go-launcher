//go:build windows

package main

import (
	"os/exec"
	"sync"
	"syscall"
	"unsafe"
)

// Windows Job Object：把启动器拉起的进程加入带 KILL_ON_JOB_CLOSE 的作业。
// 子进程自动继承作业，即使启动器被强杀/崩溃/终端关闭导致 OnShutdown 来不及执行，
// 系统也会在启动器进程退出（作业句柄关闭）时终止整棵子进程树，避免残留孤儿进程。
const (
	jobObjectExtendedLimitInformationClass = 9
	jobObjectLimitKillOnJobClose          = 0x00002000
	processSetQuota                       = 0x0100
	processTerminate                      = 0x0001
)

type jobObjectBasicLimitInformation struct {
	PerProcessUserTimeLimit int64
	PerJobUserTimeLimit     int64
	LimitFlags              uint32
	MinimumWorkingSetSize   uintptr
	MaximumWorkingSetSize   uintptr
	ActiveProcessLimit      uint32
	Affinity                uintptr
	PriorityClass           uint32
	SchedulingClass         uint32
}

type jobObjectIoCounters struct {
	ReadOperationCount  uint64
	WriteOperationCount uint64
	OtherOperationCount uint64
	ReadTransferCount   uint64
	WriteTransferCount  uint64
	OtherTransferCount  uint64
}

type jobObjectExtendedLimitInformation struct {
	BasicLimitInformation jobObjectBasicLimitInformation
	IoInfo                jobObjectIoCounters
	ProcessMemoryLimit    uintptr
	JobMemoryLimit        uintptr
	PeakProcessMemoryUsed uintptr
	PeakJobMemoryUsed     uintptr
}

var (
	modKernel32                 = syscall.NewLazyDLL("kernel32.dll")
	procCreateJobObjectW        = modKernel32.NewProc("CreateJobObjectW")
	procSetInformationJobObject = modKernel32.NewProc("SetInformationJobObject")
	procAssignProcessToJob      = modKernel32.NewProc("AssignProcessToJobObject")

	childJobOnce sync.Once
	childJob     syscall.Handle
)

// newKillOnCloseJob 创建带 KILL_ON_JOB_CLOSE 的作业对象；失败返回 0
func newKillOnCloseJob() syscall.Handle {
	h, _, _ := procCreateJobObjectW.Call(0, 0)
	if h == 0 {
		return 0
	}
	var info jobObjectExtendedLimitInformation
	info.BasicLimitInformation.LimitFlags = jobObjectLimitKillOnJobClose
	ok, _, _ := procSetInformationJobObject.Call(
		h,
		jobObjectExtendedLimitInformationClass,
		uintptr(unsafe.Pointer(&info)),
		unsafe.Sizeof(info),
	)
	if ok == 0 {
		_ = syscall.CloseHandle(syscall.Handle(h))
		return 0
	}
	return syscall.Handle(h)
}

// childJobHandle 返回进程级共享作业句柄（惰性创建；关闭句柄即触发清理）
func childJobHandle() syscall.Handle {
	childJobOnce.Do(func() {
		childJob = newKillOnCloseJob()
	})
	return childJob
}

// assignProcessToJob 将指定 PID 加入作业；失败静默忽略（仍有 taskkill 兜底）
func assignProcessToJob(job syscall.Handle, pid int) bool {
	if job == 0 || pid <= 0 {
		return false
	}
	h, err := syscall.OpenProcess(processSetQuota|processTerminate, false, uint32(pid))
	if err != nil {
		return false
	}
	defer syscall.CloseHandle(h)
	ok, _, _ := procAssignProcessToJob.Call(uintptr(job), uintptr(h))
	return ok != 0
}

// postStartProcess 启动成功后把子进程挂入作业（其派生子进程自动继承）
func postStartProcess(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	assignProcessToJob(childJobHandle(), cmd.Process.Pid)
}
