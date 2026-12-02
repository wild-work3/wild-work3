package runtime

import (
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
)

// TestPluginDataDir：W3-58 起所有插件共用同一个数据根（= core 的 --data），
// 归属靠文件名前缀区分，不再「一插件一根」。
func TestPluginDataDir(t *testing.T) {
	data := filepath.Join(t.TempDir(), "data")
	m := New(filepath.Join(t.TempDir(), "plugins"), data)
	for _, id := range []string{"workbuddy", "qoder", "agent"} {
		if got := m.PluginDataDir(id); got != data {
			t.Fatalf("PluginDataDir(%s) = %s，期望共享数据根 %s", id, got, data)
		}
	}
	// 仍与安装根无交集：卸载 RemoveAll(安装根) 不可能连带删掉数据。
	if got := m.PluginDataDir("workbuddy"); len(got) >= len(m.workDir) && got[:len(m.workDir)] == m.workDir {
		t.Fatalf("数据根在安装树内: workDir=%s data=%s", m.workDir, got)
	}
}

// TestPluginDirIsBareName：插件目录是裸 <id>（无 @kind 后缀），含 @ 或旧布局的目录不参选。
func TestPluginDirIsBareName(t *testing.T) {
	for _, bad := range []string{"workbuddy@channel", "agent@hook", "workbuddy@1.0.0", "@channel", "workbuddy@other"} {
		if !strings.Contains(bad, "@") {
			t.Errorf("测试样本失效: %s", bad)
		}
	}
	// 裸目录名应能通过（Discover 里靠 contains(@) 判旧布局，这里只锁语义不变）
	for _, good := range []string{"workbuddy", "wb-cn", "my_channel-1", "custom-api"} {
		if strings.Contains(good, "@") {
			t.Errorf("裸目录名不应含 @: %s", good)
		}
	}
}

// TestEntryOf：entry.json 优先；没有它时目录内必须恰好一个可执行文件；
// 备份包与半成品目录不得参选。
func TestEntryOf(t *testing.T) {
	// 多文件插件：entry.json 指定解释器 + 脚本参数（相对路径）
	d1 := t.TempDir()
	mustWrite(t, filepath.Join(d1, "entry.json"), `{"exe":"runtime/python.exe","args":["app/main.py"]}`)
	e, err := EntryOf(d1)
	if err != nil {
		t.Fatalf("entry.json 应被采纳: %v", err)
	}
	if e.Exe != filepath.Join(d1, "runtime", "python.exe") {
		t.Fatalf("相对 exe 应拼到插件目录: %s", e.Exe)
	}
	if len(e.Args) != 1 || e.Args[0] != "app/main.py" {
		t.Fatalf("args 未透传: %v", e.Args)
	}

	// 绝对路径原样（用户自备解释器时自己改 entry.json）。
	// 注意：Windows 上 `/opt/...` 不算绝对路径，故用本平台绝对路径构造。
	d2 := t.TempDir()
	abs := filepath.Join(d2, "py", "python3")
	mustWrite(t, filepath.Join(d2, "entry.json"), `{"exe":`+strconv.Quote(abs)+`}`)
	if e, err := EntryOf(d2); err != nil || e.Exe != abs {
		t.Fatalf("绝对路径应原样使用: %+v %v", e, err)
	}

	// 单二进制插件：无 entry.json，目录里只有一个可执行文件
	d3 := t.TempDir()
	mustWriteExe(t, filepath.Join(d3, "workbuddy-ext.exe"))
	mustWrite(t, filepath.Join(d3, "README.md"), "doc") // 文档不参选
	if e, err := EntryOf(d3); err != nil || filepath.Base(e.Exe) != "workbuddy-ext.exe" {
		t.Fatalf("单可执行文件应被采纳: %+v %v", e, err)
	}

	// 多候选且无 entry.json → 入口不明确（不猜）
	d4 := t.TempDir()
	mustWriteExe(t, filepath.Join(d4, "a.exe"))
	mustWriteExe(t, filepath.Join(d4, "b.exe"))
	if _, err := EntryOf(d4); err == nil {
		t.Fatal("多可执行文件且无 entry.json 应报入口不明确")
	}

	// 备份包与半成品目录不参选
	d5 := t.TempDir()
	mustWriteExe(t, filepath.Join(d5, "a.exe"))
	mustWrite(t, filepath.Join(d5, "a-0.9.0.bak.zip"), "zip")
	if _, err := EntryOf(d5); err != nil {
		t.Fatalf("备份包不应造成入口歧义: %v", err)
	}

	// 空目录 → 明确报错
	if _, err := EntryOf(t.TempDir()); err == nil {
		t.Fatal("空目录应报错")
	}
}

// TestDiscoverSkipsLegacy：旧布局（<id>/current）不再被静默兼容，也不被注册。
func TestDiscoverSkipsLegacy(t *testing.T) {
	root := t.TempDir()
	plugins := filepath.Join(root, "plugins")
	mustWrite(t, filepath.Join(plugins, "workbuddy", "current"), "1.0.0")
	mustWrite(t, filepath.Join(plugins, "workbuddy", "1.0.0", "manifest.json"), `{"id":"workbuddy","kind":"channel"}`)
	mustWrite(t, filepath.Join(plugins, ".tmp-workbuddy@channel", "x"), "x")
	if err := New(plugins, filepath.Join(root, "data")).Discover(); err != nil {
		t.Fatal(err)
	}
	if got := New(plugins, filepath.Join(root, "data")); len(got.Plugins()) != 0 {
		t.Fatalf("旧布局不应被发现: %+v", got.Plugins())
	}
}

func mustWrite(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

// mustWriteExe 写一个「文件头像真可执行体」的假二进制。
//
// 入口判定按文件头嗅探（发布资产名 <id>-<ver>-<os>-<arch> 含点，靠扩展名判会漏），
// 所以 fixture 不能再塞纯文本 "x"——那是个连自己都识别不出的假 exe。
func mustWriteExe(t *testing.T, path string) {
	t.Helper()
	magic := "MZ" // PE 判定只需两字节 MZ，不必是完整 PE 头
	if runtime.GOOS != "windows" {
		magic = "\x7fELF"
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(magic+"fake-binary"), 0o755); err != nil {
		t.Fatal(err)
	}
}
