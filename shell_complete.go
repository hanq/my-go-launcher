package main

import (
	"bytes"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"
)

// ShellCompletion 前端补全结果：Word 为当前待替换的词元（原样切片，含前导引号），
// Candidates 为替换整个 Word 的候选列表。
type ShellCompletion struct {
	Word       string   `json:"word"`
	Candidates []string `json:"candidates"`
}

const shellCompletionLimit = 60

// pathCommandCache PATH 可执行文件缓存（避免每次按键都全盘扫描 PATH）
type pathCommandCache struct {
	mu      sync.Mutex
	envKey  string
	loaded  time.Time
	entries []string
}

var cmdCache pathCommandCache

func isWindows() bool { return runtime.GOOS == "windows" }

// onWindows 便于测试时以参数覆盖（生产代码走 runtime.GOOS）
var onWindows = isWindows

// pathExecutables 返回 PATH 中可执行命令名列表（带缓存；Windows 去掉 PATHEXT 扩展名）
func pathExecutables() []string {
	pathEnv := os.Getenv("PATH")
	extEnv := strings.ToUpper(os.Getenv("PATHEXT"))
	cmdCache.mu.Lock()
	if cmdCache.envKey == pathEnv+"|"+extEnv && time.Since(cmdCache.loaded) < 30*time.Second {
		list := cmdCache.entries
		cmdCache.mu.Unlock()
		return list
	}
	cmdCache.mu.Unlock()

	exts := parsePathExts(extEnv)
	seen := map[string]bool{}
	var list []string
	for _, dir := range filepath.SplitList(pathEnv) {
		dir = strings.TrimSpace(strings.Trim(dir, `"`))
		if dir == "" {
			continue
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if e.IsDir() || !isExecutableEntry(e, exts) {
				continue
			}
			name := e.Name()
			if onWindows() {
				ext := filepath.Ext(name)
				if ext == "" {
					continue
				}
				lower := strings.ToLower(ext)
				if !shellContainsStr(exts, lower) {
					continue
				}
				name = name[:len(name)-len(ext)]
				if name == "" {
					continue
				}
			}
			key := name
			if onWindows() {
				key = strings.ToLower(name)
			}
			if seen[key] {
				continue
			}
			seen[key] = true
			list = append(list, name)
		}
	}
	sort.Slice(list, func(i, j int) bool {
		return strings.ToLower(list[i]) < strings.ToLower(list[j])
	})

	cmdCache.mu.Lock()
	cmdCache.envKey = pathEnv + "|" + extEnv
	cmdCache.loaded = time.Now()
	cmdCache.entries = list
	cmdCache.mu.Unlock()
	return list
}

func parsePathExts(extEnv string) []string {
	if extEnv == "" {
		extEnv = ".COM;.EXE;.BAT;.CMD"
	}
	var exts []string
	for _, p := range strings.Split(extEnv, ";") {
		p = strings.ToLower(strings.TrimSpace(p))
		if p == "" {
			continue
		}
		if !strings.HasPrefix(p, ".") {
			p = "." + p
		}
		exts = append(exts, p)
	}
	return exts
}

func isExecutableEntry(e os.DirEntry, exts []string) bool {
	if onWindows() {
		ext := strings.ToLower(filepath.Ext(e.Name()))
		return ext != "" && shellContainsStr(exts, ext)
	}
	info, err := e.Info()
	if err != nil {
		return false
	}
	return info.Mode()&0111 != 0
}

func shellContainsStr(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

func shellBuiltins(kind string) []string {
	common := []string{
		"cd", "pwd", "echo", "ls", "dir", "cat", "cp", "mv", "rm", "mkdir", "rmdir", "touch", "clear", "cls",
		"exit", "help", "history", "git", "go",
	}
	switch kind {
	case "powershell", "pwsh":
		return append(common,
			"Get-ChildItem", "Set-Location", "Get-Location", "Get-Content", "Set-Content", "Add-Content",
			"Remove-Item", "Copy-Item", "Move-Item", "New-Item", "Rename-Item", "Test-Path", "Select-String",
			"Select-Object", "Where-Object", "ForEach-Object", "Sort-Object", "Measure-Object", "Format-Table",
			"Get-Process", "Stop-Process", "Start-Process", "Get-Command", "Get-Help", "Get-Item", "Get-ItemProperty",
			"Set-ItemProperty", "Invoke-WebRequest", "Invoke-RestMethod", "Out-File", "Write-Output", "Write-Host",
			"Export-Csv", "Import-Csv", "ConvertTo-Json", "ConvertFrom-Json", "Join-Path", "Split-Path", "Resolve-Path",
			"Push-Location", "Pop-Location", "Start-Sleep", "Get-Date", "Get-EnvironmentVariable",
		)
	case "cmd":
		return append(common, "type", "copy", "move", "del", "erase", "rd", "md", "ren", "set", "where", "findstr", "start")
	default:
		return append(common, "export", "source", "alias", "which", "head", "tail", "find", "grep", "sed", "awk", "chmod", "ln", "ps", "kill")
	}
}

// parseCompletionWord 提取行尾正在补全的词元（原始文本，含引号）及是否为命令名位置
func parseCompletionWord(line string) (word string, isCommand bool) {
	// 找最后一个未加引号的分隔符之后的位置作为当前命令段
	quote := byte(0)
	segStart := 0
	for i := 0; i < len(line); i++ {
		c := line[i]
		if quote != 0 {
			if c == quote {
				quote = 0
			}
			continue
		}
		switch c {
		case '\'', '"':
			quote = c
		case '|', ';', '&':
			segStart = i + 1
		}
	}
	segment := line[segStart:]
	// 在命令段内找最后一个词元起点
	q := byte(0)
	inWord := false
	wordStart := len(segment)
	for i := 0; i < len(segment); i++ {
		c := segment[i]
		if q != 0 {
			if c == q {
				q = 0
			}
			continue
		}
		switch c {
		case ' ', '\t':
			inWord = false
			continue
		case '\'', '"':
			q = c
		}
		if !inWord {
			inWord = true
			wordStart = i
		}
	}
	if !inWord {
		// 行尾为空白：当前词为空；命令位置取决于该段是否已有内容
		before := strings.TrimSpace(segment)
		if before == "" {
			return "", true
		}
		return "", false
	}
	word = segment[wordStart:]
	before := strings.TrimSpace(segment[:wordStart])
	return word, before == ""
}

// cdLikeCommand 判断当前命令段是否为目录切换类命令（参数只补全目录）
func cdLikeCommand(segmentPrefix string) bool {
	fields := strings.Fields(segmentPrefix)
	if len(fields) != 1 {
		return false
	}
	switch strings.ToLower(fields[0]) {
	case "cd", "chdir", "set-location", "sl", "pushd", "ls", "dir", "get-childitem", "gci":
		return true
	}
	return false
}

// completeLine 计算补全候选：命令位置补全内建命令 / PATH 可执行文件 / 当前目录项；
// 参数位置优先识别 npm/pnpm/yarn 子命令与 package.json scripts、go 子命令与 main 包，
// 其余位置按当前会话工作目录补全路径。
func completeLine(line, cwd, kind string) ShellCompletion {
	word, isCommandPos := parseCompletionWord(line)
	// 当前命令段（用于识别 cd/ls 等只补目录的命令与 npm/go 上下文）
	seg := line
	if idx := strings.LastIndexAny(seg, "|;&"); idx >= 0 {
		seg = seg[idx+1:]
	}
	if !isCommandPos {
		prefix := seg
		if word != "" && strings.HasSuffix(prefix, word) {
			prefix = prefix[:len(prefix)-len(word)]
		}
		fields := strings.Fields(prefix)
		if res, ok := completeKnownCLI(word, fields, cwd); ok {
			return res
		}
		cdLike := cdLikeCommand(strings.TrimSpace(prefix))
		return completePathWord(word, cwd, cdLike)
	}
	// 命令位置
	if word == "" {
		// 空词不弹出候选（避免刚回车就刷一屏）
		return ShellCompletion{Word: word}
	}
	if strings.HasPrefix(word, "~") || strings.ContainsAny(word, `/\`) || strings.HasPrefix(word, ".") {
		return completePathWord(word, cwd, false)
	}
	set := map[string]string{} // lower -> 原始写法
	add := func(name string) {
		if name == "" {
			return
		}
		key := name
		if onWindows() {
			key = strings.ToLower(name)
		}
		if _, ok := set[key]; !ok {
			set[key] = name
		}
	}
	for _, b := range shellBuiltins(kind) {
		add(b)
	}
	for _, exe := range pathExecutables() {
		add(exe)
	}
	// 当前目录下的项：目录带分隔符，文件按原名（可执行或可直接运行）
	if entries, err := os.ReadDir(cwd); err == nil {
		sep := string(os.PathSeparator)
		for _, e := range entries {
			name := e.Name()
			if e.IsDir() {
				name += sep
			}
			add(name)
		}
	}
	cands := filterCandidates(word, mapKeys(set))
	// 命令位置常见排序：前缀精确匹配在前（filterCandidates 已排序）
	return ShellCompletion{Word: word, Candidates: cands}
}

func mapKeys(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for _, v := range m {
		out = append(out, v)
	}
	return out
}

// ───────────────────────── npm / go 上下文补全 ─────────────────────────

var npmSubcommands = []string{
	"run", "install", "i", "ci", "test", "start", "build", "publish", "update",
	"uninstall", "config", "cache", "ls", "view", "init", "exec", "link",
	"outdated", "prune", "rebuild", "audit", "help",
}

var yarnSubcommands = []string{
	"run", "install", "add", "remove", "upgrade", "test", "start", "build", "dlx", "exec", "list", "init", "info",
}

var goSubcommands = []string{
	"run", "build", "test", "mod", "get", "install", "vet", "fmt", "generate",
	"work", "env", "version", "list", "doc", "clean", "fix", "tool",
}

func cliName(token string) string {
	name := strings.ToLower(filepath.Base(token))
	name = strings.TrimSuffix(name, ".exe")
	name = strings.TrimSuffix(name, ".cmd")
	return name
}

// completeKnownCLI 对 npm/pnpm/yarn 与 go 的已知子命令、脚本、main 包提供候选
func completeKnownCLI(word string, before []string, cwd string) (ShellCompletion, bool) {
	if len(before) == 0 {
		return ShellCompletion{}, false
	}
	switch cliName(before[0]) {
	case "npm", "pnpm":
		if len(before) == 1 {
			return ShellCompletion{Word: word, Candidates: filterCandidatesPlain(word, npmSubcommands)}, true
		}
		if len(before) == 2 && strings.EqualFold(before[1], "run") {
			return ShellCompletion{Word: word, Candidates: filterCandidatesPlain(word, packageScripts(cwd))}, true
		}
		return ShellCompletion{}, false
	case "yarn":
		if len(before) == 1 {
			// yarn 也支持直接跟 script 名；子命令在前，脚本追加在后
			cands := append([]string{}, filterCandidatesPlain(word, yarnSubcommands)...)
			cands = appendUniqueCaseInsensitive(cands, filterCandidatesPlain(word, packageScripts(cwd)))
			return ShellCompletion{Word: word, Candidates: cands}, true
		}
		if len(before) == 2 && strings.EqualFold(before[1], "run") {
			return ShellCompletion{Word: word, Candidates: filterCandidatesPlain(word, packageScripts(cwd))}, true
		}
		return ShellCompletion{}, false
	case "go":
		if len(before) == 1 {
			return ShellCompletion{Word: word, Candidates: filterCandidatesPlain(word, goSubcommands)}, true
		}
		if len(before) == 2 && strings.EqualFold(before[1], "run") {
			pkgs := goMainPackages(cwd)
			cands := filterGoPackages(word, pkgs)
			if len(cands) > 0 || strings.TrimSpace(word) == "" {
				return ShellCompletion{Word: word, Candidates: cands}, true
			}
			// 没有匹配的 main 包时回退路径补全（如 go run ./some/file.go）
			return ShellCompletion{}, false
		}
		return ShellCompletion{}, false
	}
	return ShellCompletion{}, false
}

func appendUniqueCaseInsensitive(base, extra []string) []string {
	seen := map[string]bool{}
	for _, c := range base {
		seen[strings.ToLower(c)] = true
	}
	for _, c := range extra {
		k := strings.ToLower(c)
		if seen[k] {
			continue
		}
		seen[k] = true
		base = append(base, c)
	}
	return base
}

// filterCandidatesPlain 按前缀筛选原样候选（保持原顺序；Windows 不区分大小写，其余平台亦宽松匹配）
func filterCandidatesPlain(prefix string, all []string) []string {
	lp := strings.ToLower(prefix)
	var out []string
	seen := map[string]bool{}
	for _, c := range all {
		lc := strings.ToLower(c)
		if !strings.HasPrefix(lc, lp) {
			continue
		}
		if seen[lc] {
			continue
		}
		seen[lc] = true
		out = append(out, c)
		if len(out) >= shellCompletionLimit {
			break
		}
	}
	return out
}

// findPackageJSON 从 cwd 向上查找最近的 package.json
func findPackageJSON(cwd string) string {
	dir := cwd
	for i := 0; i < 10; i++ {
		p := filepath.Join(dir, "package.json")
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	return ""
}

type scriptCacheEntry struct {
	modTime time.Time
	size    int64
	scripts []string
}

var scriptCache struct {
	mu sync.Mutex
	m  map[string]scriptCacheEntry
}

// packageScripts 读取 package.json 中 scripts 字段的键（保持文件中的顺序）
func packageScripts(cwd string) []string {
	p := findPackageJSON(cwd)
	if p == "" {
		return nil
	}
	st, err := os.Stat(p)
	if err != nil {
		return nil
	}
	scriptCache.mu.Lock()
	if scriptCache.m == nil {
		scriptCache.m = map[string]scriptCacheEntry{}
	}
	if e, ok := scriptCache.m[p]; ok && e.modTime.Equal(st.ModTime()) && e.size == st.Size() {
		scriptCache.mu.Unlock()
		return e.scripts
	}
	scriptCache.mu.Unlock()

	raw, err := os.ReadFile(p)
	if err != nil {
		return nil
	}
	scripts := parsePackageScripts(raw)
	scriptCache.mu.Lock()
	scriptCache.m[p] = scriptCacheEntry{modTime: st.ModTime(), size: st.Size(), scripts: scripts}
	scriptCache.mu.Unlock()
	return scripts
}

// parsePackageScripts 按 JSON 出现顺序提取顶层 scripts 对象的键
func parsePackageScripts(raw []byte) []string {
	dec := json.NewDecoder(bytes.NewReader(raw))
	tok, err := dec.Token()
	if err != nil || tok != json.Delim('{') {
		return nil
	}
	var scripts []string
	for dec.More() {
		keyTok, err := dec.Token()
		if err != nil {
			return scripts
		}
		key, _ := keyTok.(string)
		if key == "scripts" {
			v, err := dec.Token()
			if err != nil || v != json.Delim('{') {
				return scripts
			}
			for dec.More() {
				kTok, err := dec.Token()
				if err != nil {
					return scripts
				}
				name, _ := kTok.(string)
				var val any
				if err := dec.Decode(&val); err != nil {
					return scripts
				}
				if name != "" {
					scripts = append(scripts, name)
				}
			}
			_, _ = dec.Token() // 结束 scripts 对象
			return scripts
		}
		var skip json.RawMessage
		if err := dec.Decode(&skip); err != nil {
			return scripts
		}
	}
	return scripts
}

type goPkgCacheEntry struct {
	at   time.Time
	pkgs []string
}

var goPkgCache struct {
	mu sync.Mutex
	m  map[string]goPkgCacheEntry
}

// goMainPackages 递归扫描当前目录下的 package main 目录，返回 . 或 ./rel 形式
func goMainPackages(cwd string) []string {
	goPkgCache.mu.Lock()
	if goPkgCache.m == nil {
		goPkgCache.m = map[string]goPkgCacheEntry{}
	}
	if e, ok := goPkgCache.m[cwd]; ok && time.Since(e.at) < 8*time.Second {
		goPkgCache.mu.Unlock()
		return e.pkgs
	}
	goPkgCache.mu.Unlock()

	clean := filepath.Clean(cwd)
	var pkgs []string
	visited := 0
	_ = filepath.WalkDir(clean, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if d != nil && d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.IsDir() {
			return nil
		}
		visited++
		if visited > 6000 {
			return filepath.SkipAll
		}
		if path != clean {
			name := strings.ToLower(d.Name())
			switch name {
			case "node_modules", "vendor", "dist", "build", "testdata", ".git", ".idea", ".vscode", "__pycache__":
				return filepath.SkipDir
			}
			if strings.HasPrefix(d.Name(), ".") {
				return filepath.SkipDir
			}
		}
		if dirHasMainPackage(path) {
			rel, err := filepath.Rel(clean, path)
			if err != nil {
				return nil
			}
			if rel == "." {
				pkgs = append(pkgs, ".")
			} else {
				pkgs = append(pkgs, "./"+filepath.ToSlash(rel))
			}
		}
		return nil
	})
	sort.Slice(pkgs, func(i, j int) bool {
		if pkgs[i] == "." {
			return true
		}
		if pkgs[j] == "." {
			return false
		}
		return pkgs[i] < pkgs[j]
	})
	if len(pkgs) > shellCompletionLimit {
		pkgs = pkgs[:shellCompletionLimit]
	}
	goPkgCache.mu.Lock()
	goPkgCache.m[cwd] = goPkgCacheEntry{at: time.Now(), pkgs: pkgs}
	goPkgCache.mu.Unlock()
	return pkgs
}

// dirHasMainPackage 判断目录内是否存在非测试的 package main 源文件
func dirHasMainPackage(dir string) bool {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := os.Open(filepath.Join(dir, name))
		if err != nil {
			continue
		}
		buf := make([]byte, 512)
		n, _ := f.Read(buf)
		_ = f.Close()
		if declaresPackageMain(buf[:n]) {
			return true
		}
	}
	return false
}

func declaresPackageMain(head []byte) bool {
	for _, line := range strings.Split(string(head), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "//") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) >= 2 && fields[0] == "package" {
			return fields[1] == "main"
		}
	}
	return false
}

// filterGoPackages 按路径/相对路径/末段目录名匹配 main 包候选
func filterGoPackages(word string, pkgs []string) []string {
	if strings.TrimSpace(word) == "" {
		out := append([]string{}, pkgs...)
		if len(out) > shellCompletionLimit {
			out = out[:shellCompletionLimit]
		}
		return out
	}
	w := strings.ToLower(filepath.ToSlash(strings.TrimSpace(word)))
	var out []string
	for _, p := range pkgs {
		c := strings.ToLower(p)
		rel := strings.TrimPrefix(c, "./")
		base := filepath.Base(rel)
		if strings.HasPrefix(c, w) || strings.HasPrefix(rel, w) || strings.HasPrefix(base, w) {
			out = append(out, p)
			if len(out) >= shellCompletionLimit {
				break
			}
		}
	}
	return out
}

// completePathWord 按当前工作目录补全路径词元
func completePathWord(word, cwd string, dirsOnly bool) ShellCompletion {
	// 拆分前导引号
	quote := byte(0)
	inner := word
	if len(inner) > 0 && (inner[0] == '\'' || inner[0] == '"') {
		quote = inner[0]
		inner = inner[1:]
	}
	// 已闭合的尾部引号也剥离后再匹配
	hadTrailingQuote := false
	if len(inner) > 0 && (inner[len(inner)-1] == '\'' || inner[len(inner)-1] == '"') {
		hadTrailingQuote = true
		inner = inner[:len(inner)-1]
	}

	expanded := inner
	if expanded == "~" || strings.HasPrefix(expanded, "~/") || strings.HasPrefix(expanded, `~\`) {
		if home, err := os.UserHomeDir(); err == nil {
			expanded = filepath.Join(home, expanded[1:])
			if strings.HasSuffix(inner, "/") || strings.HasSuffix(inner, `\`) {
				expanded += string(os.PathSeparator)
			}
		}
	}
	// 定位最后一个路径分隔符
	sepIdx := strings.LastIndexAny(expanded, `/\`)
	dirPart := ""
	basePart := expanded
	typedSep := string(os.PathSeparator)
	if sepIdx >= 0 {
		dirPart = expanded[:sepIdx+1]
		basePart = expanded[sepIdx+1:]
		if sepIdx < len(expanded) && (expanded[sepIdx] == '/' || expanded[sepIdx] == '\\') {
			typedSep = string(expanded[sepIdx])
		}
	}
	readDir := dirPart
	if readDir == "" {
		readDir = cwd
	} else if !filepath.IsAbs(readDir) && !(len(readDir) >= 2 && readDir[1] == ':') {
		readDir = filepath.Join(cwd, readDir)
	}
	entries, err := os.ReadDir(readDir)
	if err != nil {
		return ShellCompletion{Word: word}
	}

	lowerBase := strings.ToLower(basePart)
	var names []string
	for _, e := range entries {
		name := e.Name()
		if name == "." || name == ".." {
			continue
		}
		if e.IsDir() {
			name += typedSep
		} else if dirsOnly {
			continue
		}
		// 隐藏项仅在显式输入 . 前缀时提示（Unix 隐藏文件；点前缀在 Windows 不算隐藏）
		if strings.HasPrefix(e.Name(), ".") && !strings.HasPrefix(basePart, ".") && !onWindows() {
			continue
		}
		if onWindows() {
			if !strings.HasPrefix(strings.ToLower(e.Name()), lowerBase) {
				continue
			}
		} else if !strings.HasPrefix(e.Name(), basePart) {
			continue
		}
		names = append(names, name)
	}
	sort.Slice(names, func(i, j int) bool {
		a, b := names[i], names[j]
		// 目录排在文件前
		aDir := strings.HasSuffix(a, "/") || strings.HasSuffix(a, `\`)
		bDir := strings.HasSuffix(b, "/") || strings.HasSuffix(b, `\`)
		if aDir != bDir {
			return aDir
		}
		return strings.ToLower(a) < strings.ToLower(b)
	})

	prefix := dirPart
	// 若 dirPart 来自 ~ 展开，还原显示为 ~ 前缀
	if strings.HasPrefix(inner, "~") && !strings.HasPrefix(dirPart, "~") {
		// 用原始 inner 构造显示前缀
		origSep := strings.LastIndexAny(inner, `/\`)
		if origSep >= 0 {
			prefix = inner[:origSep+1]
		} else {
			prefix = ""
		}
	}
	if len(names) > shellCompletionLimit {
		names = names[:shellCompletionLimit]
	}
	cands := make([]string, 0, len(names))
	for _, n := range names {
		c := prefix + n
		if quote != 0 {
			c = string(quote) + c
			if !hadTrailingQuote && strings.ContainsAny(c, " \t") {
				c += string(quote)
			}
		}
		cands = append(cands, c)
	}
	return ShellCompletion{Word: word, Candidates: cands}
}

// filterCandidates 按前缀筛选（Windows 不区分大小写），排序后截断
func filterCandidates(prefix string, all []string) []string {
	lowerPrefix := strings.ToLower(prefix)
	var out []string
	for _, c := range all {
		match := c
		if onWindows() {
			match = strings.ToLower(c)
			if !strings.HasPrefix(match, lowerPrefix) {
				continue
			}
		} else if !strings.HasPrefix(c, prefix) {
			continue
		}
		out = append(out, c)
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := strings.ToLower(out[i]), strings.ToLower(out[j])
		if a == b {
			return out[i] < out[j]
		}
		return a < b
	})
	// 去重（Windows 大小写差异）
	seen := map[string]bool{}
	uniq := out[:0]
	for _, c := range out {
		k := c
		if onWindows() {
			k = strings.ToLower(c)
		}
		if seen[k] {
			continue
		}
		seen[k] = true
		uniq = append(uniq, c)
	}
	out = uniq
	if len(out) > shellCompletionLimit {
		out = out[:shellCompletionLimit]
	}
	return out
}

// CompleteShellLine 交互终端补全：按会话当前工作目录补全命令 / 路径
func (a *App) CompleteShellLine(commandID, line string) (ShellCompletion, error) {
	info := a.shell.Get(commandID)
	if info == nil {
		return ShellCompletion{}, nil
	}
	return completeLine(line, info.Dir, info.Shell), nil
}
