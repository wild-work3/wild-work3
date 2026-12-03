package cli

import (
	"os"
	"testing"
)

// TestDebugArgEnablesAndPropagates 锁定 W3-84：`--debug` 在任意位置生效，
// 并导出 WW3_DEBUG=1 供子进程继承（否则「全链透传」不成立）。
func TestDebugArgEnablesAndPropagates(t *testing.T) {
	SetDebug(false)
	defer SetDebug(false)
	SetTrace(false)
	defer SetTrace(false)

	a := NewApp("x", "test", "call")
	data := a.Cmd("call", "一次性调用").Str("data", "", "")
	a.Cmd("models", "模型清单")

	// 命令之后
	c, err := a.Parse([]string{"call", "--debug", "--data", "/tmp/d"})
	if err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	if c.Name != "call" || *data != "/tmp/d" {
		t.Fatalf("命令/开关解析错: %s %q", c.Name, *data)
	}
	if !DebugEnabled() {
		t.Fatal("--debug 应开启调试日志")
	}
	if os.Getenv("WW3_DEBUG") != "1" {
		t.Fatal("应导出 WW3_DEBUG=1 供子进程继承")
	}
	// 与 trace 相互独立：开 debug 不应顺带打开 trace
	if TraceEnabled() {
		t.Fatal("--debug 不应开启 --trace")
	}

	// 命令之前（全局位置）也要认
	SetDebug(false)
	if _, err := a.Parse([]string{"--debug", "models"}); err != nil {
		t.Fatalf("全局位置 --debug 解析失败: %v", err)
	}
	if !DebugEnabled() {
		t.Fatal("命令前位置的 --debug 也应生效")
	}

	// 不带命令名（落在缺省命令）
	SetDebug(false)
	if _, err := a.Parse([]string{"--debug"}); err != nil {
		t.Fatalf("缺省命令 + --debug 解析失败: %v", err)
	}
	if !DebugEnabled() {
		t.Fatal("缺省命令下 --debug 也应生效")
	}
}

// TestDebugFromEnv 环境变量是初值来源（core/gateway 给子进程注入时靠它）。
func TestDebugFromEnv(t *testing.T) {
	t.Setenv("WW3_DEBUG", "1")
	// debugOn 是包级变量，初值在 init 时算；这里直接验证 SetDebug 与环境的对应关系，
	// 避免依赖测试执行顺序去改写包级变量。
	SetDebug(false)
	if os.Getenv("WW3_DEBUG") != "" {
		t.Fatal("SetDebug(false) 应清掉 WW3_DEBUG")
	}
	SetDebug(true)
	if os.Getenv("WW3_DEBUG") != "1" {
		t.Fatal("SetDebug(true) 应设置 WW3_DEBUG=1")
	}
	SetDebug(false)
}
