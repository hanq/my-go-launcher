package main

import (
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
)

// ───────────────────────── Git 分支信息 ─────────────────────────
//
// 工作区通常包含多个子模块（各自独立仓库或 monorepo 子目录），
// 这里按启动指令批量解析其模块目录所在的 git 分支，供侧边栏每条
// 指令行与顶部程序信息区展示。非 git 目录返回空串，前端不展示。

// gitBranch 返回 dir 所在仓库的当前分支；detached HEAD 时返回短 SHA；失败返回空串
func gitBranch(dir string) string {
	if dir == "" {
		return ""
	}
	out, err := runGit(dir, "rev-parse", "--abbrev-ref", "HEAD")
	if err != nil {
		return ""
	}
	branch := strings.TrimSpace(out)
	if branch == "" {
		return ""
	}
	if branch == "HEAD" {
		// detached HEAD：短 SHA 更有辨识度
		if sha, err := runGit(dir, "rev-parse", "--short", "HEAD"); err == nil {
			branch = strings.TrimSpace(sha)
		}
	}
	return branch
}

// runGit 在 dir 中执行 git 子命令（setupProcessGroup 在 Windows 下隐藏控制台窗口，避免闪烁）
func runGit(dir string, args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	setupProcessGroup(cmd)
	out, err := cmd.Output()
	if err != nil {
		return "", err
	}
	return string(out), nil
}

// GetGitRoot 返回 dir 所在 git 仓库的根目录；非 git 仓库返回空串（不作为错误）
func (a *App) GetGitRoot(dir string) (string, error) {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return "", nil
	}
	out, err := runGit(dir, "rev-parse", "--show-toplevel")
	if err != nil {
		// 非 git 仓库属正常情况
		return "", nil
	}
	// Windows 下 git 输出正斜杠路径，统一转回本地分隔符
	return filepath.FromSlash(strings.TrimSpace(out)), nil
}
// GetGitBranches 批量获取工作区各指令模块目录的 git 分支（并行解析）。
// 返回 commandID → 分支名（非 git 仓库为空串）。
func (a *App) GetGitBranches(workspaceID string) (map[string]string, error) {
	ws := a.store.Get(workspaceID)
	if ws == nil {
		return nil, fmt.Errorf("工作区不存在")
	}
	out := make(map[string]string, len(ws.Commands))
	var mu sync.Mutex
	var wg sync.WaitGroup
	for _, c := range ws.Commands {
		wg.Add(1)
		go func(id, moduleDir, mainDir string) {
			defer wg.Done()
			dir := moduleDir
			if dir == "" {
				dir = mainDir
			}
			b := gitBranch(dir)
			mu.Lock()
			out[id] = b
			mu.Unlock()
		}(c.ID, c.ModuleDir, c.MainDir)
	}
	wg.Wait()
	return out, nil
}

// ───────────────────────── go.mod 本地变更忽略（skip-worktree） ─────────────────────────
//
// 本地调试常改 go.mod（replace 指令等），又不希望出现在 git status / 误提交。
// 通过 git update-index --skip-worktree go.mod 让 git 忽略其本地变更，
// git update-index --no-skip-worktree go.mod 解除。子模块递归遍历逐个处理，
// 未初始化、未跟踪 go.mod 的子模块自动跳过。由后端直接执行（不走交互终端），
// 避免 Windows 各 shell 对 foreach 脚本片段的引号转义差异。

// GoModSubmodule 子模块 go.mod 忽略状态
type GoModSubmodule struct {
	Path     string `json:"path"`     // 相对仓库根的路径
	HasGoMod bool   `json:"hasGoMod"` // go.mod 是否被 git 跟踪（未跟踪无法设置 skip-worktree）
	Ignored  bool   `json:"ignored"`  // 是否已设置 skip-worktree
}

// GoModSkipState 主仓库与各子模块的 go.mod 本地变更忽略状态
type GoModSkipState struct {
	IsGit      bool             `json:"isGit"`      // dir 是否位于 git 仓库内
	HasGoMod   bool             `json:"hasGoMod"`   // 主仓库 go.mod 是否被跟踪
	Ignored    bool             `json:"ignored"`    // 主仓库 go.mod 是否已忽略
	Submodules []GoModSubmodule `json:"submodules"` // 已初始化的子模块（递归）
}

// runGitErr 在 dir 中执行 git 子命令，失败时错误信息附带 stderr 内容（runGit 只回 exit status）
func runGitErr(dir string, args ...string) error {
	if _, err := runGit(dir, args...); err != nil {
		if ee, ok := err.(*exec.ExitError); ok && len(ee.Stderr) > 0 {
			return fmt.Errorf("%s（%v）", strings.TrimSpace(string(ee.Stderr)), err)
		}
		return err
	}
	return nil
}

// gitRootOf 返回 dir 所在仓库根目录；失败返回空串
func gitRootOf(dir string) string {
	out, err := runGit(dir, "rev-parse", "--show-toplevel")
	if err != nil {
		return ""
	}
	root := strings.TrimSpace(out)
	if root == "" {
		return ""
	}
	// Windows 下 git 输出正斜杠路径，统一转回本地分隔符
	return filepath.FromSlash(root)
}

// goModTracked 判断 dir 下 go.mod 是否被 git 跟踪（skip-worktree 仅对已跟踪文件有效）
func goModTracked(dir string) bool {
	out, err := runGit(dir, "ls-files", "--", "go.mod")
	return err == nil && strings.TrimSpace(out) != ""
}

// goModIgnored 判断 dir 下 go.mod 是否已设置 skip-worktree（ls-files -v 的标记位 S）
func goModIgnored(dir string) bool {
	out, err := runGit(dir, "ls-files", "-v", "--", "go.mod")
	if err != nil {
		return false
	}
	// 输出形如 "S go.mod"；小写 s 为 skip-worktree 与 assume-unchanged 叠加的边缘情况
	first := out
	if i := strings.IndexAny(first, "\r\n"); i >= 0 {
		first = first[:i]
	}
	return strings.HasPrefix(first, "S ") || strings.HasPrefix(first, "s ")
}

// submodulePaths 递归列出 root 下已初始化的子模块路径（未初始化的没有工作区，无法操作）
func submodulePaths(root string) []string {
	out, err := runGit(root, "submodule", "status", "--recursive")
	if err != nil {
		return nil
	}
	var paths []string
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimRight(line, "\r")
		if len(line) < 2 {
			continue
		}
		// 格式：<状态位><SHA> <路径> [<描述>]；状态位 '-'=未初始化（跳过），空格/+/U 均可操作
		if line[0] == '-' {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) >= 2 {
			paths = append(paths, fields[1])
		}
	}
	return paths
}

// goModSubState 单个子模块的 go.mod 状态
func goModSubState(root, path string) GoModSubmodule {
	sub := GoModSubmodule{Path: path}
	dir := filepath.Join(root, filepath.FromSlash(path))
	sub.HasGoMod = goModTracked(dir)
	if sub.HasGoMod {
		sub.Ignored = goModIgnored(dir)
	}
	return sub
}

// GetGoModSkipState 获取主仓库与各子模块的 go.mod 忽略状态（按钮渲染时判定标签/可用性）
func (a *App) GetGoModSkipState(dir string) (GoModSkipState, error) {
	st := GoModSkipState{Submodules: []GoModSubmodule{}}
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return st, nil
	}
	root := gitRootOf(dir)
	if root == "" {
		return st, nil // 非 git 仓库属正常情况：IsGit=false，前端隐藏按钮
	}
	st.IsGit = true
	st.HasGoMod = goModTracked(root)
	if st.HasGoMod {
		st.Ignored = goModIgnored(root)
	}
	// 子模块状态并行解析
	subs := submodulePaths(root)
	st.Submodules = make([]GoModSubmodule, len(subs))
	var wg sync.WaitGroup
	for i, p := range subs {
		wg.Add(1)
		go func(i int, p string) {
			defer wg.Done()
			st.Submodules[i] = goModSubState(root, p)
		}(i, p)
	}
	wg.Wait()
	return st, nil
}

// SetGoModSkipWorktree 设置/解除主仓库 go.mod 的本地变更忽略（git update-index --[no-]skip-worktree go.mod）
func (a *App) SetGoModSkipWorktree(dir string, skip bool) (string, error) {
	root := gitRootOf(strings.TrimSpace(dir))
	if root == "" {
		return "", fmt.Errorf("该指令不在 git 仓库中")
	}
	if !goModTracked(root) {
		return "", fmt.Errorf("主仓库未跟踪 go.mod，无法设置忽略")
	}
	flag := "--skip-worktree"
	if !skip {
		flag = "--no-skip-worktree"
	}
	if err := runGitErr(root, "update-index", flag, "--", "go.mod"); err != nil {
		return "", fmt.Errorf("设置 go.mod 忽略失败: %w", err)
	}
	if skip {
		return "已忽略 go.mod 本地变更（skip-worktree）", nil
	}
	return "已解除 go.mod 本地忽略", nil
}

// SetSubmodulesGoModSkipWorktree 遍历所有已初始化子模块，对跟踪 go.mod 的逐个设置/解除本地变更忽略
func (a *App) SetSubmodulesGoModSkipWorktree(dir string, skip bool) (string, error) {
	root := gitRootOf(strings.TrimSpace(dir))
	if root == "" {
		return "", fmt.Errorf("该指令不在 git 仓库中")
	}
	flag := "--skip-worktree"
	if !skip {
		flag = "--no-skip-worktree"
	}
	action := "忽略"
	if !skip {
		action = "解除忽略"
	}
	subs := submodulePaths(root)
	if len(subs) == 0 {
		return "", fmt.Errorf("当前仓库没有已初始化的子模块")
	}
	var (
		mu       sync.Mutex
		okCount  int
		failures []string
	)
	var wg sync.WaitGroup
	for _, p := range subs {
		wg.Add(1)
		go func(p string) {
			defer wg.Done()
			d := filepath.Join(root, filepath.FromSlash(p))
			if !goModTracked(d) {
				return // 子模块未跟踪 go.mod：无需处理，不计入成败
			}
			if err := runGitErr(d, "update-index", flag, "--", "go.mod"); err != nil {
				mu.Lock()
				failures = append(failures, fmt.Sprintf("%s: %v", p, err))
				mu.Unlock()
				return
			}
			mu.Lock()
			okCount++
			mu.Unlock()
		}(p)
	}
	wg.Wait()
	if len(failures) > 0 {
		return "", fmt.Errorf("子模块 go.mod %s：成功 %d 个，失败 %d 个\n%s", action, okCount, len(failures), strings.Join(failures, "\n"))
	}
	if okCount == 0 {
		return "", fmt.Errorf("没有子模块跟踪 go.mod，无需%s", action)
	}
	return fmt.Sprintf("已对 %d 个子模块的 go.mod 执行%s", okCount, action), nil
}
