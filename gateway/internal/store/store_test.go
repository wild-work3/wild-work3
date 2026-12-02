package store

import (
	"archive/zip"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// W3-58：安装目录是单版本裸 `plugins/<id>/`，卸载整目录删除即「只退软件」——
// 可变量都在共享 data 目录里，安装树里不该有凭据。
func TestUninstallRemovesWholeDir(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "agent")
	mk := func(rel string) {
		p := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	mk("agent-hook.exe")
	mk(entryMetaFile)
	if l, _ := New(root).List(); len(l) != 1 || l[0].ID != "agent" {
		t.Fatalf("应列出一个插件: %+v", l)
	}
	if err := New(root).Uninstall("agent"); err != nil {
		t.Fatalf("卸载失败: %v", err)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Errorf("安装目录应整个删除，err=%v", err)
	}
	if l, _ := New(root).List(); len(l) != 0 {
		t.Errorf("卸载后不应再列出: %+v", l)
	}
}

// 未安装的插件卸载不报错（幂等）。
func TestUninstallMissing(t *testing.T) {
	if err := New(t.TempDir()).Uninstall("nope"); err != nil {
		t.Errorf("幂等卸载应无错: %v", err)
	}
}

// 只有裸 `<id>` 目录才被当作已装插件；半成品/备份包/旧 @kind 布局一律忽略。
func TestListSkipsTmpAndBackup(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{".tmp-workbuddy", "workbuddy-1.0.0.bak.zip", "workbuddy@channel"} {
		if err := os.MkdirAll(filepath.Join(root, name), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if l, err := New(root).List(); err != nil || len(l) != 0 {
		t.Fatalf("非法目录不应列出: %+v err=%v", l, err)
	}
}

// List 只认裸 `<id>` 目录（无 @ 后缀），ID 含 `-`/`_` 原样保留。
func TestListDirName(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"workbuddy", "wb-cn", "my_ch-1_x"} {
		if err := os.MkdirAll(filepath.Join(root, name), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	l, err := New(root).List()
	if err != nil || len(l) != 3 {
		t.Fatalf("应列出三个插件: %+v err=%v", l, err)
	}
}

// zipDir + unzip 往返：备份必须能完整还原（升级失败要走这条路）。
func TestZipDirRoundTrip(t *testing.T) {
	src := t.TempDir()
	if err := os.WriteFile(filepath.Join(src, "a.exe"), []byte("bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(src, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "sub", "b.json"), []byte(`{}`), 0o644); err != nil {
		t.Fatal(err)
	}
	bak := filepath.Join(t.TempDir(), "a-1.0.0.bak.zip")
	if err := zipDir(src, bak); err != nil {
		t.Fatal(err)
	}
	// zip 包本身要能被标准库读出（备份是给用户手工还原的，不能是私有格式）
	r, err := zip.OpenReader(bak)
	if err != nil {
		t.Fatalf("备份包不是合法 zip: %v", err)
	}
	r.Close()
	dst := t.TempDir()
	if err := unzip(bak, dst); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(filepath.Join(dst, "a.exe")); err != nil || string(b) != "bin" {
		t.Fatalf("还原失败: %q %v", b, err)
	}
	if _, err := os.Stat(filepath.Join(dst, "sub", "b.json")); err != nil {
		t.Fatalf("子目录未还原: %v", err)
	}
}

// 单文件插件的发布资产是**裸二进制**（不再是 zip）：装完后入口就是那个文件名，
// 且必须保留可执行位——Linux/macOS 上丢了 0755 就 spawn 不起来（Windows 无此位，不看）。
func TestStageBareBinaryKeepsExecBit(t *testing.T) {
	root := t.TempDir()
	stage := filepath.Join(root, "stage")
	if err := os.MkdirAll(stage, 0o755); err != nil {
		t.Fatal(err)
	}
	// 模拟 download 落地的裸二进制（FetchFile 以 0644 创建，安装器必须自己补可执行位）
	pkg := filepath.Join(root, "pkg")
	if err := os.WriteFile(pkg, []byte("#!/bin/sh\necho hi\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	name := "kilo-1.0.1-linux-amd64"
	if err := moveFile(pkg, filepath.Join(stage, name)); err != nil {
		t.Fatal(err)
	}
	ent, err := pickEntry(stage)
	if err != nil {
		t.Fatalf("裸二进制应被识别为入口: %v", err)
	}
	if filepath.Base(ent) != name {
		t.Fatalf("入口名应为资产文件名 %q，实际 %q", name, filepath.Base(ent))
	}
	if b, err := os.ReadFile(ent); err != nil || len(b) == 0 {
		t.Fatalf("二进制内容丢失: %v", err)
	}
	if runtime.GOOS != "windows" {
		fi, err := os.Stat(ent)
		if err != nil {
			t.Fatal(err)
		}
		if fi.Mode().Perm()&0o111 == 0 {
			t.Fatalf("裸二进制必须可执行，实际权限 %v", fi.Mode().Perm())
		}
	}
}
