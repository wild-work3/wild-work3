package meta

// 思考档位三字段的回归（W3-32）。
//
// 口径来自旧版 dev/internal/provider/provider.go 的 CleanEfforts 与
// handler.buildModelEntry：「上游没给合法列表就不编档」（Buddy2api v2.1.11
// 的 never invent effort lists 原则）。

import (
	"encoding/json"
	"testing"
)

// CleanEfforts 去空白、去重保序、丢空串；全部无效返回 nil（不是空切片）。
func TestCleanEfforts(t *testing.T) {
	cases := []struct {
		in   []string
		want []string
	}{
		{nil, nil},
		{[]string{}, nil},
		{[]string{"", "  ", "\t"}, nil},
		{[]string{"low"}, []string{"low"}},
		{[]string{" low ", "medium", "low"}, []string{"low", "medium"}}, // 去空白 + 去重保序
		{[]string{"", "high", "", "low"}, []string{"high", "low"}},      // 丢空串但保序
	}
	for _, c := range cases {
		got := CleanEfforts(c.in)
		if len(got) != len(c.want) {
			t.Fatalf("CleanEfforts(%q) = %q，期望 %q", c.in, got, c.want)
		}
		for i := range got {
			if got[i] != c.want[i] {
				t.Fatalf("CleanEfforts(%q) = %q，期望 %q", c.in, got, c.want)
			}
		}
		// nil 与空切片必须能区分：全部无效时必须是 nil（omitempty 才不输出）
		if len(c.want) == 0 && got != nil {
			t.Fatalf("CleanEfforts(%q) 应返回 nil，实际是非 nil 空切片", c.in)
		}
	}
}

// ModelInfo 未声明档位时三个字段都必须从 JSON 里消失（omitempty + nil）。
func TestModelInfoEffortsOmitempty(t *testing.T) {
	raw, err := json.Marshal(ModelInfo{ID: "chatgpt/gpt-6"})
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"efforts", "default_effort", "can_disable_thinking"} {
		if _, ok := m[k]; ok {
			t.Fatalf("未声明档位时不该输出 %s：%s", k, raw)
		}
	}
}

// 声明了档位时三字段都能序列化，且 can_disable_thinking 的三态保留（false 不等于未声明）。
func TestModelInfoEffortsMarshal(t *testing.T) {
	no := false
	mi := ModelInfo{
		ID:                 "gemini/gemini-3.8-flash",
		Efforts:            []string{"low", "medium", "high", "tiered"},
		DefaultEffort:      "medium",
		CanDisableThinking: &no,
	}
	raw, err := json.Marshal(mi)
	if err != nil {
		t.Fatal(err)
	}
	var back ModelInfo
	if err := json.Unmarshal(raw, &back); err != nil {
		t.Fatal(err)
	}
	if len(back.Efforts) != 4 || back.Efforts[3] != "tiered" {
		t.Fatalf("Efforts 未正确往返：%+v", back.Efforts)
	}
	if back.DefaultEffort != "medium" {
		t.Fatalf("DefaultEffort 未正确往返：%q", back.DefaultEffort)
	}
	if back.CanDisableThinking == nil || *back.CanDisableThinking {
		t.Fatalf("CanDisableThinking=false 必须能往返（nil 会被当成未声明）：%v", back.CanDisableThinking)
	}
}

// UI 声明的合法性（entry 相对路径）与 Manifest 序列化（无 UI 时字段消失）。
func TestManifestUI(t *testing.T) {
	// 无 UI：字段不出现（omitempty）
	raw, err := json.Marshal(Manifest{ID: "x"})
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	if _, ok := m["ui"]; ok {
		t.Fatalf("未声明 UI 时不该输出 ui 字段：%s", raw)
	}

	// 有 UI：能往返
	man := Manifest{ID: "myplugin", UI: &UI{
		Main:     []Slot{{ID: "home", Title: "我的插件", Entry: "ui/index.html"}},
		Settings: []Slot{{ID: "opts", Title: "设置", Entry: "settings.html"}},
	}}
	raw, err = json.Marshal(man)
	if err != nil {
		t.Fatal(err)
	}
	var back Manifest
	if err := json.Unmarshal(raw, &back); err != nil {
		t.Fatal(err)
	}
	if !back.UI.HasAny() || len(back.UI.Main) != 1 || back.UI.Main[0].Entry != "ui/index.html" {
		t.Fatalf("UI 未正确往返：%+v", back.UI)
	}
}

func TestValidEntry(t *testing.T) {
	valid := []string{"index.html", "ui/index.html", "settings.html", "a/b/c.js", "x.html"}
	for _, e := range valid {
		if !ValidEntry(e) {
			t.Fatalf("ValidEntry(%q) 应合法", e)
		}
	}
	invalid := []string{"", "/index.html", "../x.html", "a/../b.html", "a//b", "a\\b", "x.html?a=1", "x.html#f", "http://x", "./x.html", "a/./b"}
	for _, e := range invalid {
		if ValidEntry(e) {
			t.Fatalf("ValidEntry(%q) 应非法", e)
		}
	}
}

// Slots 按能力声明推导：无 kind 分类，一个插件可同时注册多个插槽。
func TestSlots(t *testing.T) {
	eq := func(got []string, want ...string) {
		if len(got) != len(want) {
			t.Fatalf("slots=%v 期望 %v", got, want)
		}
		for i := range want {
			if got[i] != want[i] {
				t.Fatalf("slots=%v 期望 %v", got, want)
			}
		}
	}
	// 模型服务（对话）
	eq(Manifest{Capabilities: Capabilities{Conversation: []string{"chat.generate"}}}.Slots(), "model")
	// 模型服务（生图/决策，非流式）
	eq(Manifest{Capabilities: Capabilities{Control: []string{"images.generate", "systemone.decide"}}}.Slots(), "model")
	// 拦截器
	eq(Manifest{Capabilities: Capabilities{Conversation: []string{"hook.stream", "request.prepare"}}}.Slots(), "hook")
	// 仪表盘与配置界面是两个独立插槽
	m := Manifest{UI: &UI{Main: []Slot{{ID: "a", Title: "A", Entry: "a.html"}}, Settings: []Slot{{ID: "b", Title: "B", Entry: "b.html"}}}}
	eq(m.Slots(), "dashboard", "settings")
	// 只有仪表盘、没有配置界面
	m2 := Manifest{UI: &UI{Main: []Slot{{ID: "a", Title: "A", Entry: "a.html"}}}}
	eq(m2.Slots(), "dashboard")
	// 三合一：agent-hook 形态（hook + 仪表盘 + 工具）
	m3 := Manifest{
		Capabilities: Capabilities{Conversation: []string{"hook.stream"}, Control: []string{"guard.check"}},
		UI:           &UI{Main: []Slot{{ID: "a", Title: "A", Entry: "a.html"}}},
		Tools:        []Tool{{ID: "check-text", Description: "d", Method: "guard.check"}},
	}
	eq(m3.Slots(), "hook", "dashboard", "tool")
	// 空 manifest：无任何插槽
	eq(Manifest{}.Slots())
}
