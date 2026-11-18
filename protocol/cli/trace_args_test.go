package cli

import (
	"os"
	"testing"
)

// `--trace` 是全组件通用开关：任意位置出现都生效，且从参数里摘掉（各命令 FlagSet 不认它），
// 同时导出 WW3_TRACE 让子进程（core → 插件）继承（W3-59 契约）。
func TestTraceFlagAnywhere(t *testing.T) {
	defer SetTrace(false)
	a := NewApp("x", "test", "call")
	c := a.Cmd("call", "一次性调用")
	data := c.Str("data", "", "数据目录")
	if _, err := a.Parse([]string{"call", "--trace", "--data", "/tmp/d"}); err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	if !TraceEnabled() {
		t.Fatal("--trace 应开启落盘")
	}
	if os.Getenv("WW3_TRACE") != "1" {
		t.Fatal("应导出 WW3_TRACE=1 供子进程继承")
	}
	if *data != "/tmp/d" {
		t.Fatalf("--trace 之外的开关应正常解析，得到 %q", *data)
	}

	// 不带命令名（落在缺省命令）也要认
	SetTrace(false)
	b := NewApp("x", "test", "call")
	_ = b.Cmd("call", "一次性调用").Str("data", "", "")
	if _, err := b.Parse([]string{"--trace"}); err != nil {
		t.Fatalf("缺省命令 + --trace 解析失败: %v", err)
	}
	if !TraceEnabled() {
		t.Fatal("缺省命令下 --trace 也应生效")
	}
}
