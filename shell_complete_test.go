package main

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestParseCompletionWord(t *testing.T) {
	cases := []struct {
		line  string
		word  string
		isCmd bool
	}{
		{"go", "go", true},
		{"go r", "r", false},
		{"git status && ec", "ec", true},
		{"", "", true},
		{"go ", "", false},
		{"cd ./cmd/", "./cmd/", false},
		{"echo 'hello wor", "'hello wor", false},
		{"ls | gr", "gr", true},
	}
	for _, c := range cases {
		word, isCmd := parseCompletionWord(c.line)
		if word != c.word || isCmd != c.isCmd {
			t.Errorf("parseCompletionWord(%q) = (%q,%v), want (%q,%v)", c.line, word, isCmd, c.word, c.isCmd)
		}
	}
}

func TestParseCdTarget(t *testing.T) {
	cases := []struct {
		line string
		want string
		ok   bool
	}{
		{"cd sub", "sub", true},
		{"cd ..", "..", true},
		{"cd /d D:\\work", "D:\\work", true},
		{"cd", "", true},
		{"Set-Location './a b'", "./a b", true},
		{"cd -", "-", false},
		{"go run .", "", false},
		{"echo cd", "", false},
	}
	for _, c := range cases {
		got, ok := parseCdTarget(c.line)
		if got != c.want || ok != c.ok {
			t.Errorf("parseCdTarget(%q) = (%q,%v), want (%q,%v)", c.line, got, ok, c.want, c.ok)
		}
	}
}

func TestCompletePathWord(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "cmd"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "internal"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"go.mod", "README.md"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	res := completePathWord("./c", dir, false)
	if res.Word != "./c" {
		t.Fatalf("word = %q", res.Word)
	}
	if len(res.Candidates) != 1 || !strings.HasPrefix(res.Candidates[0], "./cmd") {
		t.Fatalf("candidates = %v", res.Candidates)
	}

	res = completePathWord("", dir, true)
	// 目录优先，且只补目录
	if len(res.Candidates) == 0 {
		t.Fatalf("expected dir candidates")
	}
	for _, c := range res.Candidates {
		if !strings.HasSuffix(c, string(os.PathSeparator)) {
			t.Fatalf("non-dir candidate for dirsOnly: %q", c)
		}
	}

	res = completePathWord("go", dir, false)
	if len(res.Candidates) != 1 || res.Candidates[0] != "go.mod" {
		t.Fatalf("file completion = %v", res.Candidates)
	}
}

func TestCompleteLineCommand(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "zzdir"), 0o755); err != nil {
		t.Fatal(err)
	}
	// 命令位置：当前目录项 + 内建命令都应可补全（前缀唯一更快）
	res := completeLine("zz", dir, "bash")
	if res.Word != "zz" {
		t.Fatalf("word = %q", res.Word)
	}
	found := false
	for _, c := range res.Candidates {
		if strings.HasPrefix(c, "zzdir") {
			found = true
		}
	}
	if !found {
		t.Fatalf("candidates missing zzdir: %v", res.Candidates)
	}
	// 参数位置（cd）应只补目录
	sub := filepath.Join(dir, "sub")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	res = completeLine("cd s", dir, "bash")
	if !reflect.DeepEqual(res.Candidates, []string{"sub" + string(os.PathSeparator)}) {
		t.Fatalf("cd completion = %v", res.Candidates)
	}
}

func TestCompleteNpmAndGoContexts(t *testing.T) {
	dir := t.TempDir()
	pkg := `{
  "name": "demo",
  "scripts": {
    "dev": "vite",
    "build": "vite build",
    "test": "vitest"
  }
}`
	if err := os.WriteFile(filepath.Join(dir, "package.json"), []byte(pkg), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "cmd", "panel-app"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "lib"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main\nfunc main(){}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "cmd", "panel-app", "main.go"), []byte("// comment\npackage main\nfunc main(){}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "lib", "lib.go"), []byte("package lib\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// npm 子命令
	res := completeLine("npm ", dir, "powershell")
	if res.Word != "" || len(res.Candidates) == 0 || res.Candidates[0] != "run" {
		t.Fatalf("npm subcommands = %+v", res)
	}
	// npm run <script>：保持 package.json 顺序
	res = completeLine("npm run ", dir, "powershell")
	if res.Word != "" || !reflect.DeepEqual(res.Candidates, []string{"dev", "build", "test"}) {
		t.Fatalf("npm run scripts = %+v", res)
	}
	res = completeLine("npm run d", dir, "powershell")
	if res.Word != "d" || !reflect.DeepEqual(res.Candidates, []string{"dev"}) {
		t.Fatalf("npm run d = %+v", res)
	}

	// go 子命令与 go run main 包
	res = completeLine("go ", dir, "powershell")
	if res.Word != "" || len(res.Candidates) == 0 || res.Candidates[0] != "run" {
		t.Fatalf("go subcommands = %+v", res)
	}
	res = completeLine("go run ", dir, "powershell")
	if res.Word != "" || !reflect.DeepEqual(res.Candidates, []string{".", "./cmd/panel-app"}) {
		t.Fatalf("go run packages = %+v", res)
	}
	res = completeLine("go run ./c", dir, "powershell")
	if res.Word != "./c" || !reflect.DeepEqual(res.Candidates, []string{"./cmd/panel-app"}) {
		t.Fatalf("go run ./c = %+v", res)
	}
}

func TestFilterStdoutStripsSplitMarker(t *testing.T) {
	var lastDone shellDoneEvent
	m := &ShellManager{emit: func(event string, data any) {
		if event == "shell:done" {
			lastDone = data.(shellDoneEvent)
		}
	}}
	s := &shellSession{
		info:    ShellSessionInfo{ID: "sid", CommandID: "cid", Dir: "/tmp"},
		manager: m,
	}
	s.pendingMarkers = []string{shellMarkerPrefix + "1" + shellMarkerSuffix}

	// 标记被拆在多个输出块中，且前后都有普通输出
	part1, toks1 := s.filterStdout("hello\n@@GLD", false)
	part2, toks2 := s.filterStdout("ONE_1@@\r\nworld\n", false)
	if part1+part2 != "hello\nworld\n" {
		t.Fatalf("got %q", part1+part2)
	}
	if len(toks1) != 0 || len(toks2) != 1 {
		t.Fatalf("tokens = %v / %v", toks1, toks2)
	}
	for _, tok := range append(toks1, toks2...) {
		s.matchMarker(tok)
	}
	if lastDone.CommandID != "cid" || lastDone.SessionID != "sid" {
		t.Fatalf("done event not emitted: %+v", lastDone)
	}
	if len(s.pendingMarkers) != 0 {
		t.Fatalf("pending markers = %v", s.pendingMarkers)
	}
}
