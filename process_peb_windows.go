//go:build windows

package main

import (
	"encoding/binary"
	"errors"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	processQueryInformation = 0x0400
	processVMRead           = 0x0010
	maxRemoteStringLen      = 32768 * 2
	maxRemoteEnvLen         = 1 << 20
)

var errRemoteShortRead = errors.New("short remote read")

// processBasicInformation 对应 PROCESS_BASIC_INFORMATION（NtQueryInformationProcess 的 0 号信息类）
type processBasicInformation struct {
	ExitStatus                   uintptr
	PebBaseAddress               uintptr
	AffinityMask                 uintptr
	BasePriority                 uintptr
	UniqueProcessID              uintptr
	InheritedFromUniqueProcessID uintptr
}

// readProcessDetails 读取目标进程的当前工作目录、命令行与环境变量。
// 仅用于进程归属识别（辅助匹配），任何一步失败都返回空串，不影响进程枚举。
func readProcessDetails(pid uint32) (cwd, commandLine, env string) {
	if pid == 0 {
		return
	}
	h, err := windows.OpenProcess(processQueryInformation|processVMRead, false, pid)
	if err != nil {
		return
	}
	defer windows.CloseHandle(h)

	var pbi processBasicInformation
	if err := windows.NtQueryInformationProcess(
		h,
		0,
		unsafe.Pointer(&pbi),
		uint32(unsafe.Sizeof(pbi)),
		nil,
	); err != nil || pbi.PebBaseAddress == 0 {
		return
	}

	// 判断目标进程位数：64 位宿主打开 32 位 WOW64 进程时，PEB 与进程参数结构偏移不同
	ptrSize := 8
	target64 := unsafe.Sizeof(uintptr(0)) == 8
	if target64 {
		var wow bool
		if err := windows.IsWow64Process(h, &wow); err == nil && wow {
			target64 = false
		}
	} else {
		target64 = false
	}

	var pebParamsOff, curDirOff, cmdLineOff, envOff int
	if target64 {
		ptrSize = 8
		pebParamsOff = 0x20
		curDirOff = 0x38
		cmdLineOff = 0x70
		envOff = 0x80
	} else {
		ptrSize = 4
		pebParamsOff = 0x10
		curDirOff = 0x24
		cmdLineOff = 0x40
		envOff = 0x48
	}

	params, ok := readRemotePtr(h, pbi.PebBaseAddress+uintptr(pebParamsOff), ptrSize)
	if !ok || params == 0 {
		return
	}

	bufPtrOff := ptrSize
	if ptrSize == 4 {
		bufPtrOff = 4
	} else {
		bufPtrOff = 8
	}

	cwd = readRemoteUnicodeString(h, params+uintptr(curDirOff), ptrSize, bufPtrOff)
	commandLine = readRemoteUnicodeString(h, params+uintptr(cmdLineOff), ptrSize, bufPtrOff)
	if envPtr, ok := readRemotePtr(h, params+uintptr(envOff), ptrSize); ok && envPtr != 0 {
		env = readRemoteEnvBlock(h, envPtr)
	}
	return
}

func readRemote(h windows.Handle, addr uintptr, buf []byte) error {
	if addr == 0 || len(buf) == 0 {
		return errRemoteShortRead
	}
	var n uintptr
	if err := windows.ReadProcessMemory(h, addr, &buf[0], uintptr(len(buf)), &n); err != nil {
		return err
	}
	if n < uintptr(len(buf)) {
		return errRemoteShortRead
	}
	return nil
}

func readRemotePtr(h windows.Handle, addr uintptr, ptrSize int) (uintptr, bool) {
	buf := make([]byte, ptrSize)
	if err := readRemote(h, addr, buf); err != nil {
		return 0, false
	}
	if ptrSize == 8 {
		return uintptr(binary.LittleEndian.Uint64(buf)), true
	}
	return uintptr(binary.LittleEndian.Uint32(buf)), true
}

func readRemoteUnicodeString(h windows.Handle, usAddr uintptr, ptrSize, bufPtrOff int) string {
	hdr := make([]byte, bufPtrOff+ptrSize)
	if err := readRemote(h, usAddr, hdr); err != nil {
		return ""
	}
	length := int(binary.LittleEndian.Uint16(hdr[0:2]))
	if length <= 0 {
		return ""
	}
	if length > maxRemoteStringLen {
		length = maxRemoteStringLen
	}
	var ptr uintptr
	if ptrSize == 8 {
		ptr = uintptr(binary.LittleEndian.Uint64(hdr[bufPtrOff:]))
	} else {
		ptr = uintptr(binary.LittleEndian.Uint32(hdr[bufPtrOff:]))
	}
	if ptr == 0 {
		return ""
	}
	raw := make([]byte, length)
	if err := readRemote(h, ptr, raw); err != nil {
		return ""
	}
	return decodeRemoteUTF16(raw)
}

// readRemoteEnvBlock 读取目标进程环境块（以双 NUL 结尾的 UTF-16 字符串块）
func readRemoteEnvBlock(h windows.Handle, addr uintptr) string {
	var raw []byte
	for len(raw) < maxRemoteEnvLen {
		chunk, ok := readRemoteChunk(h, addr+uintptr(len(raw)))
		if !ok || len(chunk) == 0 {
			break
		}
		raw = append(raw, chunk...)
		if hasRemoteEnvEnd(raw) {
			break
		}
	}
	return decodeRemoteUTF16(raw)
}

func readRemoteChunk(h windows.Handle, addr uintptr) ([]byte, bool) {
	sizes := []int{4096, 1024, 256, 64, 16}
	for _, size := range sizes {
		buf := make([]byte, size)
		if err := readRemote(h, addr, buf); err == nil {
			return buf, true
		}
	}
	return nil, false
}

func hasRemoteEnvEnd(raw []byte) bool {
	for i := 0; i+4 <= len(raw); i += 2 {
		if raw[i] == 0 && raw[i+1] == 0 && raw[i+2] == 0 && raw[i+3] == 0 {
			return true
		}
	}
	return false
}

func decodeRemoteUTF16(raw []byte) string {
	n := len(raw) / 2
	if n == 0 {
		return ""
	}
	u := make([]uint16, n)
	for i := 0; i < n; i++ {
		u[i] = binary.LittleEndian.Uint16(raw[i*2:])
	}
	return string(utf16.Decode(u))
}
