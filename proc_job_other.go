//go:build !windows

package main

import "os/exec"

// postStartProcess 非 Windows 平台无需额外处理：Unix 侧已通过独立进程组整组终止
func postStartProcess(_ *exec.Cmd) {}
