package meta

// Tool 类型与校验的单元测试（W3-66/W3-67：manifest.tools 字段，单一 rpc 形态）。

import (
	"encoding/json"
	"strings"
	"testing"
)

// ValidToolID 边界：长度 2~41、首字母小写、其余小写字母/数字/连字符。
func TestValidToolID(t *testing.T) {
	valid := []string{"query", "web-query", "conv-list", "a1", strings.Repeat("a", 41), "q2-x", "ab-c-d"}
	for _, id := range valid {
		if !ValidToolID(id) {
			t.Errorf("应合法: %q", id)
		}
	}
	invalid := []string{"", "a", "A", "1a", "-a", "a_", "a.b", "a b", "a/", "a#b", strings.Repeat("a", 42)}
	for _, id := range invalid {
		if ValidToolID(id) {
			t.Errorf("应非法: %q", id)
		}
	}
}

func TestToolEnablePolicy(t *testing.T) {
	for _, tc := range []struct {
		policy string
		legacy bool
		want   string
	}{
		{"", false, ToolRequiredDefaultOff}, {"", true, ToolRequiredDefaultOn},
		{ToolRequired, false, ToolRequired}, {ToolRequiredDefaultOn, false, ToolRequiredDefaultOn},
		{ToolRequiredDefaultOff, true, ToolRequiredDefaultOff},
	} {
		x := Tool{ID: "ab", Description: "d", Method: "m", EnablePolicy: tc.policy, DefaultEnabled: tc.legacy}
		if err := x.Validate(); err != nil || x.EffectiveEnablePolicy() != tc.want {
			t.Errorf("%+v: policy=%q err=%v", tc, x.EffectiveEnablePolicy(), err)
		}
	}
	x := Tool{ID: "ab", Description: "d", Method: "m", EnablePolicy: "invalid"}
	if err := x.Validate(); err == nil {
		t.Fatal("未知策略必须拒绝")
	}
}

func tool(id, method, output string) Tool {
	return Tool{ID: id, Description: "desc", Method: method, Output: output}
}

func TestToolValidate(t *testing.T) {
	ok := []Tool{
		tool("query", "knowledge.query", ""),
		tool("conv-list", "conv.list", "json"),
		tool("web-query", "web.query", "text"),
	}
	for _, x := range ok {
		if err := x.Validate(); err != nil {
			t.Errorf("应通过 %+v: %v", x, err)
		}
	}

	bad := []struct {
		name string
		t    Tool
		want string
	}{
		{"非法 id", tool("Bad_ID", "m", ""), "id 非法"},
		{"缺 description", Tool{ID: "query", Method: "m"}, "description"},
		// 单一形态：method 是必填，没有「某种 kind 才要 method」的分支了
		{"缺 method", Tool{ID: "query", Description: "d"}, "缺少 method"},
		{"method 只有空白", Tool{ID: "query", Description: "d", Method: "   "}, "缺少 method"},
		{"非法 output", tool("qq", "m", "csv"), "output 非法"},
		// 已删的旧枚举值必须被拒（不是静默忽略）
		{"output=file 已删", tool("qq", "m", "file"), "output 非法"},
		{"output=stream 已删", tool("qq", "m", "stream"), "output 非法"},
		{"负超时", Tool{ID: "qq", Description: "d", Method: "m", TimeoutSeconds: -1}, "不能为负"},
	}
	for _, c := range bad {
		if err := c.t.Validate(); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: 想得到含 %q 的错误，实际 %v", c.name, c.want, err)
		}
	}
}

// params 必须能解析成 JSON 对象（Schema 顶层必为 object）。
func TestToolValidateParams(t *testing.T) {
	ok := Tool{ID: "qq", Description: "d", Method: "m",
		Params: json.RawMessage(`{"type":"object","properties":{"limit":{"type":"integer"}}}`)}
	if err := ok.Validate(); err != nil {
		t.Errorf("合法 params 应通过: %v", err)
	}
	notJSON := Tool{ID: "qq", Description: "d", Method: "m", Params: json.RawMessage(`{`)}
	if err := notJSON.Validate(); err == nil || !strings.Contains(err.Error(), "不是合法 JSON") {
		t.Errorf("坏 JSON 应报错: %v", err)
	}
	notObj := Tool{ID: "qq", Description: "d", Method: "m", Params: json.RawMessage(`[1,2]`)}
	if err := notObj.Validate(); err == nil || !strings.Contains(err.Error(), "JSON 对象") {
		t.Errorf("非对象 params 应报错: %v", err)
	}
}

// Manifest 序列化：tools 字段能带上且 omitempty 生效；**不再出现 exec 子对象**。
func TestManifestToolsJSON(t *testing.T) {
	var m Manifest
	b, _ := json.Marshal(m)
	if strings.Contains(string(b), "tools") {
		t.Errorf("空 tools 不该出现: %s", b)
	}
	m.Tools = []Tool{{ID: "query", Description: "d", Method: "accounts.list"}}
	b, _ = json.Marshal(m)
	s := string(b)
	if !strings.Contains(s, `"tools"`) || !strings.Contains(s, `"query"`) {
		t.Errorf("tools 应序列化: %s", s)
	}
	if !strings.Contains(s, `"method":"accounts.list"`) {
		t.Errorf("method 应在顶层: %s", s)
	}
	if strings.Contains(s, `"exec"`) {
		t.Errorf("旧 exec 子对象不该再出现: %s", s)
	}
}

// 旧写法（只有 exec、没有顶层 method）必须被判不合法——不做静默兼容（W3-37 定案 4）。
func TestToolOldShapeRejected(t *testing.T) {
	var t1 Tool
	if err := json.Unmarshal([]byte(`{"id":"x1","description":"d","exec":{"kind":"rpc","method":"accounts.list"}}`), &t1); err != nil {
		t.Fatal(err)
	}
	if err := t1.Validate(); err == nil || !strings.Contains(err.Error(), "缺少 method") {
		t.Errorf("旧 exec 形状应被判缺 method，实际 %v", err)
	}
}
