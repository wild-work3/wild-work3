package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"wild-work3/main/protocol/cli"
)

// 调试级别（W3-87 三级）：PUT 只持久化、不立刻改运行时（要重启才传给 core 与插件），
// 回执必须明说"重启后生效"，不能让人以为已经生效。
func TestGatewayTraceLevelPersistsWithoutRuntimeToggle(t *testing.T) {
	cli.SetTraceLevel(cli.TraceOff)
	defer cli.SetTraceLevel(cli.TraceOff)
	dir := t.TempDir()
	cfg := newGWConfig(dir)
	put := func(body string) {
		t.Helper()
		w := httptest.NewRecorder()
		gwConfigHandler(cfg, nil)(w, httptest.NewRequest(http.MethodPut, "/gw/config", strings.NewReader(body)))
		if w.Code != http.StatusOK {
			t.Fatalf("PUT: %d %s", w.Code, w.Body.String())
		}
		if !strings.Contains(w.Body.String(), "重启 gateway 后生效") {
			t.Fatalf("misleading response: %s", w.Body.String())
		}
	}

	put(`{"trace_level":"verbose"}`)
	if cli.TraceLevelOf() != cli.TraceOff {
		t.Fatalf("PUT 不应立刻改运行时级别，实得 %v", cli.TraceLevelOf())
	}
	if got := newGWConfig(dir).Get().traceLevel(); got != cli.TraceVerbose {
		t.Fatalf("verbose 未持久化，实得 %v", got)
	}

	// GET 只暴露三级字段，不再暴露历史两个布尔
	w := httptest.NewRecorder()
	gwConfigHandler(cfg, nil)(w, httptest.NewRequest(http.MethodGet, "/gw/config", nil))
	var state map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &state); err != nil {
		t.Fatalf("GET 解析失败: %v", err)
	}
	if state["trace_level"] != "verbose" {
		t.Fatalf("GET trace_level: %v", state["trace_level"])
	}
	if _, has := state["trace"]; has {
		t.Error("不应再返回历史字段 trace")
	}
	if _, has := state["debug"]; has {
		t.Error("不应再返回历史字段 debug")
	}

	// 合法值都能写；非法值忽略（不报错、不改当前值）
	put(`{"trace_level":"on"}`)
	if got := newGWConfig(dir).Get().traceLevel(); got != cli.TraceOn {
		t.Fatalf("on 未持久化，实得 %v", got)
	}
	w = httptest.NewRecorder()
	gwConfigHandler(cfg, nil)(w, httptest.NewRequest(http.MethodPut, "/gw/config", strings.NewReader(`{"trace_level":"garbage"}`)))
	if got := newGWConfig(dir).Get().traceLevel(); got != cli.TraceOn {
		t.Fatalf("非法值不应改动，实得 %v", got)
	}
}

// 历史配置字段仍被读取并折算（老 config.json 里 trace=true / debug=true 不能悄悄失效）。
//
// 注意历史字段**只能从磁盘读到**，PUT 不再接受它们——那是新 API，只认 trace_level。
// 这样老配置平滑过渡，新写入永远只有一种形态。
func TestGatewayTraceLevelLegacyFields(t *testing.T) {
	cases := []struct {
		body string
		want cli.TraceLevel
	}{
		{`{}`, cli.TraceOff},
		{`{"trace":true}`, cli.TraceVerbose},
		{`{"debug":true}`, cli.TraceOn},
		{`{"trace":true,"debug":true}`, cli.TraceVerbose},  // verbose 优先
		{`{"trace_level":"on","trace":true}`, cli.TraceOn}, // 新字段优先
	}
	for _, c := range cases {
		dir := t.TempDir()
		writeGatewaySection(t, dir, c.body)
		if got := newGWConfig(dir).Get().traceLevel(); got != c.want {
			t.Errorf("%s: 期望 %v，实得 %v", c.body, c.want, got)
		}
	}

	// 写新字段后历史字段清零：老文件 trace=true（verbose），PUT trace_level=off 之后必须是 off，
	// 否则会残留「新值 off、旧值 trace=true」被判成 verbose 的鬼状态。
	dir := t.TempDir()
	writeGatewaySection(t, dir, `{"trace":true}`)
	cfg := newGWConfig(dir)
	if got := cfg.Get().traceLevel(); got != cli.TraceVerbose {
		t.Fatalf("前置：老文件应读到 verbose，实得 %v", got)
	}
	w := httptest.NewRecorder()
	gwConfigHandler(cfg, nil)(w, httptest.NewRequest(http.MethodPut, "/gw/config", strings.NewReader(`{"trace_level":"off"}`)))
	g := newGWConfig(dir).Get()
	if g.Trace || g.Debug {
		t.Fatalf("写 trace_level 后历史字段应清零，实得 trace=%v debug=%v", g.Trace, g.Debug)
	}
	if got := g.traceLevel(); got != cli.TraceOff {
		t.Fatalf("应得 off，实得 %v", got)
	}
}

// writeGatewaySection 直接往 <dir>/config.json 写 gateway 段（模拟老版本留下的配置文件）。
func writeGatewaySection(t *testing.T, dir, gw string) {
	t.Helper()
	doc := `{"gateway":` + gw + `}`
	if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte(doc), 0o600); err != nil {
		t.Fatalf("写 config.json: %v", err)
	}
}
