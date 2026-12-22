package cli

import (
	"os"
	"strings"
	"testing"
)

// 三级调试开关（W3-87）：`--trace off|on|verbose` 在任意位置生效，值从参数里摘掉，
// 并把同一级别导出给子进程（契约要求「一次开启全链生效」）。
func TestTraceLevelFlagAnywhere(t *testing.T) {
	defer SetTraceLevel(TraceOff)
	a := NewApp("x", "test", "call")
	c := a.Cmd("call", "一次性调用")
	data := c.Str("data", "", "数据目录")

	// 命令之后，带值
	if _, err := a.Parse([]string{"call", "--trace", "on", "--data", "/tmp/d"}); err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	if got := TraceLevelOf(); got != TraceOn {
		t.Fatalf("--trace on 应得到 on，实得 %v", got)
	}
	if os.Getenv("WW3_TRACE") != "on" {
		t.Fatalf("应导出 WW3_TRACE=on 供子进程继承，实得 %q", os.Getenv("WW3_TRACE"))
	}
	if *data != "/tmp/d" {
		t.Fatalf("--trace 之外的开关应正常解析，得到 %q", *data)
	}
	// on 不落报文、只提日志级别
	if TraceEnabled() {
		t.Fatal("on 级别不应开启完整报文落盘")
	}
	if !DebugEnabled() {
		t.Fatal("on 级别应开启调试日志")
	}

	// 命令之前（全局位置）+ verbose
	SetTraceLevel(TraceOff)
	if _, err := a.Parse([]string{"--trace", "verbose", "call", "--data", "/tmp/d"}); err != nil {
		t.Fatalf("全局位置 --trace verbose 解析失败: %v", err)
	}
	if got := TraceLevelOf(); got != TraceVerbose {
		t.Fatalf("应得到 verbose，实得 %v", got)
	}
	if !TraceEnabled() {
		t.Fatal("verbose 应开启完整报文落盘")
	}

	// 不带命令名（落在缺省命令）
	SetTraceLevel(TraceOff)
	b := NewApp("x", "test", "call")
	_ = b.Cmd("call", "一次性调用").Str("data", "", "")
	if _, err := b.Parse([]string{"--trace", "off"}); err != nil {
		t.Fatalf("缺省命令 + --trace off 解析失败: %v", err)
	}
	if TraceLevelOf() != TraceOff {
		t.Fatalf("--trace off 应关闭，实得 %v", TraceLevelOf())
	}
}

// 历史写法必须仍然有效（不静默失效）：裸 --trace = verbose，--debug = on。
// 它们已弃用但**不删**，否则老脚本/老命令行的行为会悄悄变。
func TestTraceLegacyFlagsStillWork(t *testing.T) {
	defer SetTraceLevel(TraceOff)

	a := NewApp("x", "test", "call")
	_ = a.Cmd("call", "一次性调用").Str("data", "", "")

	// 裸 --trace（W3-59 语义：落完整报文）
	SetTraceLevel(TraceOff)
	if _, err := a.Parse([]string{"call", "--trace", "--data", "/tmp/d"}); err != nil {
		t.Fatalf("裸 --trace 解析失败: %v", err)
	}
	if TraceLevelOf() != TraceVerbose {
		t.Fatalf("裸 --trace 应等价 verbose，实得 %v", TraceLevelOf())
	}

	// --debug（W3-84 语义：只提日志级别）
	SetTraceLevel(TraceOff)
	if _, err := a.Parse([]string{"call", "--debug", "--data", "/tmp/d"}); err != nil {
		t.Fatalf("--debug 解析失败: %v", err)
	}
	if TraceLevelOf() != TraceOn {
		t.Fatalf("--debug 应等价 on，实得 %v", TraceLevelOf())
	}

	// --debug 不得把已是 verbose 的级别降下来（老命令行里两个都写的情况）
	SetTraceLevel(TraceVerbose)
	if _, err := a.Parse([]string{"call", "--debug", "--data", "/tmp/d"}); err != nil {
		t.Fatalf("verbose + --debug 解析失败: %v", err)
	}
	if TraceLevelOf() != TraceVerbose {
		t.Fatalf("--debug 不应降低 verbose，实得 %v", TraceLevelOf())
	}
}

// 环境变量初始化：WW3_TRACE 三级 + 历史 WW3_DEBUG 映射为 on。
func TestTraceLevelFromEnv(t *testing.T) {
	cases := map[string]TraceLevel{
		"":        TraceOff,
		"off":     TraceOff,
		"on":      TraceOn,
		"verbose": TraceVerbose,
		"1":       TraceVerbose, // 历史 WW3_TRACE=1 曾是「落完整报文」
		"true":    TraceVerbose,
	}
	for v, want := range cases {
		t.Setenv("WW3_TRACE", v)
		t.Setenv("WW3_DEBUG", "")
		if got := envTraceLevel(); got != want {
			t.Errorf("WW3_TRACE=%q 应得 %v，实得 %v", v, want, got)
		}
	}
	// 历史 WW3_DEBUG=1 → on
	t.Setenv("WW3_TRACE", "")
	t.Setenv("WW3_DEBUG", "1")
	if got := envTraceLevel(); got != TraceOn {
		t.Errorf("WW3_DEBUG=1 应得 on，实得 %v", got)
	}
}

// off 时必须清掉历史变量，否则子进程会把它当有效值（父 off / 子 on）。
func TestTraceLevelOffClearsLegacyEnv(t *testing.T) {
	t.Setenv("WW3_DEBUG", "1")
	SetTraceLevel(TraceOn)
	SetTraceLevel(TraceOff)
	if os.Getenv("WW3_DEBUG") != "" {
		t.Fatal("SetTraceLevel(off) 应清掉 WW3_DEBUG")
	}
	if os.Getenv("WW3_TRACE") != "off" {
		t.Fatalf("SetTraceLevel(off) 应导出 WW3_TRACE=off，实得 %q", os.Getenv("WW3_TRACE"))
	}
}

// 非法级别值不应被当成 off 静默接受。
func TestParseTraceLevelRejectsGarbage(t *testing.T) {
	for _, bad := range []string{"", "yes-please", "3", "debug"} {
		if _, ok := ParseTraceLevel(bad); ok {
			t.Errorf("%q 不应被接受为级别", bad)
		}
	}
	for _, good := range []string{"off", "on", "verbose", "OFF", " On "} {
		if _, ok := ParseTraceLevel(good); !ok {
			t.Errorf("%q 应被接受为级别", good)
		}
	}
}

// CLI 开关标记：只有 --trace / --debug 走 setTraceLevelFromCLI（TraceFromCLI=true），
// 配置补位走 SetTraceLevel（false）。gateway 靠这个分辩「--trace on 是用户刚敲的」
// 与「WW3_TRACE 是环境里残留的」——前者优先级最高，后者应被 config 的 off 盖掉。
func TestTraceFromCLIFlag(t *testing.T) {
	defer SetTraceLevel(TraceOff)
	a := NewApp("x", "test", "call")
	_ = a.Cmd("call", "一次性调用").Str("data", "", "")
	if _, err := a.Parse([]string{"call", "--trace", "on"}); err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	if !TraceFromCLI() {
		t.Fatal("--trace on 应标记为 CLI 来源")
	}
	if TraceLevelOf() != TraceOn {
		t.Fatalf("--trace on 应得到 on，实得 %v", TraceLevelOf())
	}
	SetTraceLevel(TraceOff)
	if TraceFromCLI() {
		t.Fatal("SetTraceLevel（配置补位）不应被当成 CLI 来源")
	}
	if _, err := a.Parse([]string{"call", "--debug"}); err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	if !TraceFromCLI() || TraceLevelOf() != TraceOn {
		t.Fatalf("--debug 应标为 CLI 来源且级别 on，实得 %v/%v", TraceFromCLI(), TraceLevelOf())
	}
}

// TestTraceDoesNotScanAfterDashDash（W3-96）：`--` 之后是工具自定义参数，不能被当作 --trace。
func TestTraceDoesNotScanAfterDashDash(t *testing.T) {
	defer SetTraceLevel(TraceOff)
	a := NewApp("x", "test", "call")
	tc := a.Cmd("tool", "工具入口")
	tc.Str("command", "", "")
	tc.Str("data", "", "")
	SetTraceLevel(TraceOff)
	if _, err := a.Parse([]string{"tool", "--command", "p", "--", "--trace", "gone"}); err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	if TraceLevelOf() != TraceOff {
		t.Fatalf("-- 之后的 --trace 不应生效: %v", TraceLevelOf())
	}
	if strings.Join(tc.Args(), " ") != "--trace gone" {
		t.Fatalf("-- 之后应原样保留: %v", tc.Args())
	}
}
