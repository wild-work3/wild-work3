package meta

// Tool 类型与校验的单元测试（W3-96：manifest.tools 为普通 CLI 工具 + 紧凑参数表）。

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
	for _, tc := range []struct{ policy, want string }{
		{"", ToolRequiredDefaultOff},
		{ToolRequired, ToolRequired},
		{ToolRequiredDefaultOn, ToolRequiredDefaultOn},
		{ToolRequiredDefaultOff, ToolRequiredDefaultOff},
	} {
		x := Tool{ID: "ab", Description: "d", EnablePolicy: tc.policy}
		if err := x.Validate(); err != nil || x.EffectiveEnablePolicy() != tc.want {
			t.Errorf("policy=%q err=%v got=%q", tc.policy, err, x.EffectiveEnablePolicy())
		}
	}
	x := Tool{ID: "ab", Description: "d", EnablePolicy: "invalid"}
	if err := x.Validate(); err == nil {
		t.Fatal("未知策略必须拒绝")
	}
}

func tool(id string) Tool { return Tool{ID: id, Description: "desc"} }

func TestToolValidate(t *testing.T) {
	ok := []Tool{
		tool("query"),
		tool("conv-list"),
		{ID: "parse", Description: "d", Params: map[string]ToolParam{
			"config-file": {Type: ToolParamFile, Required: true, Description: "输入文件"},
			"limit":       {Type: ToolParamInteger, Default: 20},
			"refs":        {Type: ToolParamFileList},
			"out-dir":     {Type: ToolParamOutputDir},
		}},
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
		{"非法 id", tool("Bad_ID"), "id 非法"},
		{"缺 description", Tool{ID: "query"}, "description"},
		{"负超时", Tool{ID: "qq", Description: "d", TimeoutSeconds: -1}, "不能为负"},
		{"非法参数名", Tool{ID: "qq", Description: "d", Params: map[string]ToolParam{"Bad": {Type: ToolParamString}}}, "参数名"},
		{"非法参数类型", Tool{ID: "qq", Description: "d", Params: map[string]ToolParam{"x": {Type: "str"}}}, "type 非法"},
		{"enum 用在整数", Tool{ID: "qq", Description: "d", Params: map[string]ToolParam{"x": {Type: ToolParamInteger, Enum: []string{"a"}}}}, "enum 只能"},
		{"输出参数 required", Tool{ID: "qq", Description: "d", Params: map[string]ToolParam{"out": {Type: ToolParamOutputFile, Required: true}}}, "不能声明 required"},
		{"文件参数有默认值", Tool{ID: "qq", Description: "d", Params: map[string]ToolParam{"f": {Type: ToolParamFile, Default: "a.txt"}}}, "不能有 default"},
	}
	for _, c := range bad {
		if err := c.t.Validate(); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: 想得到含 %q 的错误，实际 %v", c.name, c.want, err)
		}
	}
}

func TestToolOutputs(t *testing.T) {
	mk := func(ps map[string]ToolParam) Tool {
		return Tool{ID: "tt", Description: "d", Params: ps}
	}
	if err := mk(map[string]ToolParam{"out": {Type: ToolParamOutputFile}}).ValidateOutputs(); err != nil {
		t.Fatalf("单个 output_file 应通过: %v", err)
	}
	if err := mk(map[string]ToolParam{"a": {Type: ToolParamOutputFile}, "b": {Type: ToolParamOutputFile}}).ValidateOutputs(); err == nil {
		t.Fatal("两个 output_file 应拒绝")
	}
	if err := mk(map[string]ToolParam{"d": {Type: ToolParamOutputDir}, "e": {Type: ToolParamOutputDir}}).ValidateOutputs(); err == nil {
		t.Fatal("两个 output_dir 应拒绝")
	}
	if err := mk(map[string]ToolParam{"f": {Type: ToolParamOutputFile}, "d": {Type: ToolParamOutputDir}}).ValidateOutputs(); err == nil {
		t.Fatal("output_file 与 output_dir 并存应拒绝")
	}
}

// Manifest 序列化：params 为扁平参数表（不是 JSON Schema）；旧字段 method/output/default_enabled 不出现。
func TestManifestToolsJSON(t *testing.T) {
	var m Manifest
	b, _ := json.Marshal(m)
	if strings.Contains(string(b), "tools") {
		t.Errorf("空 tools 不该出现: %s", b)
	}
	m.Tools = []Tool{{ID: "query", Description: "d", Params: map[string]ToolParam{"q": {Type: ToolParamString, Required: true}}}}
	b, _ = json.Marshal(m)
	s := string(b)
	for _, want := range []string{`"tools"`, `"query"`, `"params"`, `"required":true`, `"type":"string"`} {
		if !strings.Contains(s, want) {
			t.Errorf("缺少 %s: %s", want, s)
		}
	}
	for _, bad := range []string{`"method"`, `"output"`, `"default_enabled"`, `"properties"`} {
		if strings.Contains(s, bad) {
			t.Errorf("旧字段 %s 不该出现: %s", bad, s)
		}
	}
}

func TestToolJSONSchema(t *testing.T) {
	tl := Tool{ID: "parse", Description: "d", Params: map[string]ToolParam{
		"config-file": {Type: ToolParamFile, Required: true},
		"limit":       {Type: ToolParamInteger, Default: 20},
		"refs":        {Type: ToolParamFileList},
		"out":         {Type: ToolParamOutputFile},
	}}
	var got map[string]any
	if err := json.Unmarshal(tl.JSONSchema(), &got); err != nil {
		t.Fatal(err)
	}
	props := got["properties"].(map[string]any)
	if _, ok := props["out"]; ok {
		t.Error("输出参数不应出现在 LLM Schema")
	}
	if props["config-file"].(map[string]any)["type"] != "string" {
		t.Errorf("file 应按 string 暴露: %v", props)
	}
	if len(got["required"].([]any)) != 1 || got["required"].([]any)[0] != "config-file" {
		t.Errorf("required 不对: %v", got["required"])
	}
}

func TestParseToolArgs(t *testing.T) {
	pt := map[string]ToolParam{
		"text":    {Type: ToolParamString, Required: true},
		"limit":   {Type: ToolParamInteger, Default: 20},
		"verbose": {Type: ToolParamBoolean},
		"tags":    {Type: ToolParamStringList},
		"meta":    {Type: ToolParamJSON},
		"src":     {Type: ToolParamFile},
	}
	got, err := ParseToolArgs(pt, []string{"--text", "hi", "--verbose", "--tags", "a", "--tags", "b",
		"--meta", `{"k":1}`, "--src", "/tmp/a.txt", "--limit=5"})
	if err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	if got["text"] != "hi" || got["verbose"] != true || got["limit"].(int64) != 5 || got["src"] != "/tmp/a.txt" {
		t.Fatalf("解析结果不对: %+v", got)
	}
	if tags, _ := got["tags"].([]string); len(tags) != 2 || tags[0] != "a" || tags[1] != "b" {
		t.Fatalf("重复开关应保序累积: %v", got["tags"])
	}
	if got["meta"].(map[string]any)["k"] != float64(1) {
		t.Fatalf("json 参数不对: %v", got["meta"])
	}
	// 布尔 false
	got, _ = ParseToolArgs(map[string]ToolParam{"b": {Type: ToolParamBoolean}}, []string{"--b=false"})
	if got["b"] != false {
		t.Fatalf("--b=false 应为 false: %v", got["b"])
	}
	// default 补缺
	got, _ = ParseToolArgs(map[string]ToolParam{"limit": {Type: ToolParamInteger, Default: 20}}, nil)
	if got["limit"] != 20 {
		t.Fatalf("default 未补: %v", got)
	}
	// 错误：未知参数 / 缺必填 / 缺值 / 类型错
	for _, args := range [][]string{
		{"--nope", "1"},
		{},
		{"--text"},
		{"--text", "a", "--limit", "abc"},
		{"--text", "a", "--meta", "{"},
	} {
		if _, err := ParseToolArgs(pt, args); err == nil {
			t.Errorf("应报错: %v", args)
		}
	}
}

func TestRenderToolHelp(t *testing.T) {
	tl := Tool{ID: "parse", Description: "解析文档", Params: map[string]ToolParam{
		"config-file": {Type: ToolParamFile, Required: true, Description: "配置文件"},
		"format":      {Type: ToolParamString, Enum: []string{"md", "txt"}, Default: "md"},
	}}
	h := RenderToolHelp(tl, "x.exe")
	for _, want := range []string{"--command parse", "配置文件", "file", "必填", "md|txt"} {
		if !strings.Contains(h, want) {
			t.Errorf("手册缺少 %q:\n%s", want, h)
		}
	}
}
