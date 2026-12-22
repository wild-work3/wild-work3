package runtime

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"wild-work3/main/protocol/meta"
)

// fakeToolScript 写一个最小「插件」：`tool --command <id> -- <args>` → stdout JSON。
// 用 shell 脚本（GOOS=unix）或 .cmd（windows）模拟；只靠 argv，不依赖协议。
func fakeToolPlugin(t *testing.T, dir string, m meta.Manifest, body string) *Plugin {
	t.Helper()
	var exe string
	if runtime.GOOS == "windows" {
		exe = filepath.Join(dir, "p.cmd")
		// %* 透传全部参数到脚本；cmd 下用 findstr 太弱，这里让 .cmd 调 go run? 不——直接
		// 用 PowerShell 不靠谱，改用 Go 测试二进制自身作为插件（见 TestMain）。
		_ = exe
	} else {
		exe = filepath.Join(dir, "p.sh")
		if err := os.WriteFile(exe, []byte("#!/bin/sh\n"+body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return &Plugin{Met: m, Exe: exe, Dir: dir}
}

func TestRunToolArgsAndFlags(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX 脚本夹具；Windows 路径由 TestMain 子进程模式覆盖")
	}
	dir := t.TempDir()
	m := meta.Manifest{ID: "p", Tools: []meta.Tool{{ID: "echo", Description: "d"}}}
	// 脚本把全部 argv 以 JSON 回显到 stdout
	script := `printf '{"args":['
first=1
for a in "$@"; do
  if [ $first -eq 0 ]; then printf ','; fi
  first=0
  printf '"%s"' "$a"
done
printf ']}'
`
	p := fakeToolPlugin(t, dir, m, script)
	mgr := New(t.TempDir(), dir)
	mgr.Register(p)

	res, err := mgr.RunTool(context.Background(), "p", ToolExecOptions{
		Command: "echo", Args: []string{"--limit", "20", "--text", "hi"}, Auth: "u1", Config: `{"base_url":"http://x"}`,
	})
	if err != nil {
		t.Fatalf("RunTool: %v", err)
	}
	if res.ExitCode != 0 {
		t.Fatalf("exit=%d stderr=%s", res.ExitCode, res.Stderr)
	}
	s := res.Stdout
	for _, want := range []string{
		`"tool"`, `"--data"`, `"--auth"`, `"u1"`, `"--config"`, `"--command"`, `"echo"`, `"--"`,
		`"--limit"`, `"20"`, `"--text"`, `"hi"`,
	} {
		if !strings.Contains(s, want) {
			t.Errorf("stdout 缺少 %s: %s", want, s)
		}
	}
	// --command 必须出现在 -- 之前，工具参数在 -- 之后
	ci, di := strings.Index(s, `"echo"`), strings.Index(s, `"--"`)
	if ci < 0 || di < 0 || ci > di {
		t.Errorf("--command 应在 -- 之前: %s", s)
	}
}

func TestRunToolExitCodeAndTimeout(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX 脚本夹具")
	}
	dir := t.TempDir()
	m := meta.Manifest{ID: "p", Tools: []meta.Tool{{ID: "fail", Description: "d"}}}
	p := fakeToolPlugin(t, dir, m, `echo '{"ok":false,"code":"bad_params","error":"nope"}'
exit 2
`)
	mgr := New(t.TempDir(), dir)
	mgr.Register(p)
	res, err := mgr.RunTool(context.Background(), "p", ToolExecOptions{Command: "fail"})
	if err != nil {
		t.Fatalf("RunTool: %v", err)
	}
	if res.ExitCode != 2 || !strings.Contains(res.Stdout, "bad_params") {
		t.Fatalf("exit=%d stdout=%s", res.ExitCode, res.Stdout)
	}
	// 超时
	m2 := meta.Manifest{ID: "p2", Tools: []meta.Tool{{ID: "slow", Description: "d"}}}
	dir2 := t.TempDir()
	p2 := &Plugin{Met: m2, Exe: fakeToolPlugin(t, dir2, m2, "sleep 5\n").Exe, Dir: dir2}
	mgr.Register(p2)
	res, err = mgr.RunTool(context.Background(), "p2", ToolExecOptions{Command: "slow", Timeout: 300 * 1_000_000})
	if err != nil {
		t.Fatalf("RunTool: %v", err)
	}
	if !res.TimedOut {
		t.Fatalf("应超时: %+v", res)
	}
	// 未安装插件
	if _, err := mgr.RunTool(context.Background(), "nope", ToolExecOptions{Command: "x"}); err == nil {
		t.Fatal("未安装应报错")
	}
}
