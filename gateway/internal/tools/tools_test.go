package tools

// /tools/* 网关路由 + 渲染逻辑（fake IPC，不打真实 core）。

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"wild-work3/main/protocol/jsonl"
	"wild-work3/main/protocol/rpc"
)

type fakeIPC struct {
	tools []Tool
	res   json.RawMessage // tools.invoke 的 result
	err   error
}

func (f *fakeIPC) Invoke(ctx context.Context, method string, params any) (jsonl.Msg, error) {
	switch method {
	case "tools.list":
		b, _ := json.Marshal(f.tools)
		return jsonl.Msg{Result: b}, nil
	case "tools.invoke":
		if f.err != nil {
			return jsonl.Msg{}, f.err
		}
		return jsonl.Msg{Result: f.res}, nil
	}
	return jsonl.Msg{}, fmt.Errorf("unknown method %s", method)
}

func newHandler() (*Handler, *fakeIPC) {
	f := &fakeIPC{tools: []Tool{
		{PluginID: "glm", ToolID: "image", Description: "生图", Enabled: true, Output: "text", Method: "images.generate",
			Params: json.RawMessage(`{"type":"object","properties":{"prompt":{"type":"string"}}}`)},
		{PluginID: "glm", ToolID: "secret", Description: "未启用", Enabled: false, Method: "glm.secret"},
		{PluginID: "chatgpt", ToolID: "conv-list", Description: "列会话", Enabled: true, Output: "json", Method: "conv.list"},
	}}
	return &Handler{IPC: f}, f
}

func do(h *Handler, method, path, body string) *httptest.ResponseRecorder {
	mux := http.NewServeMux()
	h.Routes(mux)
	var r *http.Request
	if body != "" {
		r = httptest.NewRequest(method, path, strings.NewReader(body))
	} else {
		r = httptest.NewRequest(method, path, nil)
	}
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, r)
	return w
}

// 目录只列启用工具。
func TestCatalogOnlyEnabled(t *testing.T) {
	h, _ := newHandler()
	w := do(h, http.MethodGet, "/tools", "")
	var out []Tool
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatalf("响应不是数组: %v", err)
	}
	if len(out) != 2 || out[0].ToolID != "image" || out[1].ToolID != "conv-list" {
		t.Fatalf("目录应只含 2 个启用工具，实际 %+v", out)
	}
}

// 手册含描述 + 参数 Schema。
func TestManual(t *testing.T) {
	h, _ := newHandler()
	w := do(h, http.MethodGet, "/tools/glm/image", "")
	if w.Code != 200 {
		t.Fatalf("应 200，实际 %d", w.Code)
	}
	body := w.Body.String()
	if !strings.Contains(body, "生图") || !strings.Contains(body, `"prompt"`) {
		t.Fatalf("手册缺内容: %s", body)
	}
}

// GET 未启用/不存在 → 404（详情是 agent 视角，禁用的不可见）。
//
// POST 不再在 gateway 拦未启用的：那种调用要落台账（否则“被禁用的工具被反复敲”在台账里
// 完全看不见），所以交给 core 回 403/404 并记账。
func TestNotFound(t *testing.T) {
	h, _ := newHandler()
	if w := do(h, http.MethodGet, "/tools/glm/secret", ""); w.Code != 404 {
		t.Fatalf("未启用应 404，实际 %d", w.Code)
	}
	if w := do(h, http.MethodGet, "/tools/no/such", ""); w.Code != 404 {
		t.Fatalf("不存在应 404，实际 %d", w.Code)
	}
}

// POST 未启用工具：gateway 照常转发给 core，core 回 not_supported → 501（并记账）。
func TestInvokeDisabledGoesToCore(t *testing.T) {
	h, f := newHandler()
	f.err = &rpc.RPCError{Kind: "not_supported", Scope: "channel", Message: "工具未启用: glm/secret（请在面板里开启）"}
	w := do(h, http.MethodPost, "/tools/glm/secret", `{}`)
	if w.Code != http.StatusNotImplemented {
		t.Fatalf("未启用应由 core 回 501，实际 %d（body=%s）", w.Code, w.Body.String())
	}
}

// text 输出解包纯文本；json 输出（含未声明 output 的默认）原样 JSON。
func TestInvokeRendering(t *testing.T) {
	h, f := newHandler()
	f.res = json.RawMessage(`"已生成 1 张图"`)
	w := do(h, http.MethodPost, "/tools/glm/image", `{"params":{"prompt":"柴犬"}}`)
	if w.Code != 200 || w.Body.String() != "已生成 1 张图" {
		t.Fatalf("text 应解包纯文本: code=%d body=%q", w.Code, w.Body.String())
	}
	f.res = json.RawMessage(`[{"id":"c1","title":"x"}]`)
	w = do(h, http.MethodPost, "/tools/chatgpt/conv-list", `{}`)
	var arr []map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &arr); err != nil || len(arr) != 1 {
		t.Fatalf("json 应原样 JSON: %v body=%s", err, w.Body.String())
	}
}

// 未声明 output 的工具：默认就是 json（不再“猜”成 text）。
func TestInvokeDefaultOutputIsJSON(t *testing.T) {
	h, f := newHandler()
	// 字符串 result + 未声明 output → 必须原样回 JSON 字符串（不得擅自解包）
	f.tools = append(f.tools, Tool{PluginID: "x", ToolID: "plain", Description: "d", Enabled: true, Method: "m"})
	f.res = json.RawMessage(`"hello"`)
	w := do(h, http.MethodPost, "/tools/x/plain", `{}`)
	if w.Code != 200 {
		t.Fatalf("应 200，实际 %d", w.Code)
	}
	var s string
	if err := json.Unmarshal(w.Body.Bytes(), &s); err != nil || s != "hello" {
		t.Fatalf("默认 output=json 应原样回 JSON 字符串: %v body=%s", err, w.Body.String())
	}
	if ct := w.Header().Get("Content-Type"); !strings.Contains(ct, "application/json") {
		t.Fatalf("默认应为 application/json，实际 %q", ct)
	}
}

// 详情是 JSON（机器可读）：含底层方法、参数 Schema、调用方式，不再渲染 markdown 手册。
func TestDetailJSON(t *testing.T) {
	h, _ := newHandler()
	w := do(h, http.MethodGet, "/tools/glm/image", "")
	if w.Code != 200 {
		t.Fatalf("详情应 200，实际 %d", w.Code)
	}
	if ct := w.Header().Get("Content-Type"); !strings.Contains(ct, "application/json") {
		t.Fatalf("详情应为 JSON，实际 %q", ct)
	}
	var v map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &v); err != nil {
		t.Fatalf("详情不是 JSON: %v（body=%s）", err, w.Body.String())
	}
	if v["method"] != "images.generate" {
		t.Fatalf("应列出底层方法: %v", v["method"])
	}
	if v["params"] == nil {
		t.Fatalf("应透传参数 Schema: %v", v)
	}
	if v["output"] != "text" {
		t.Fatalf("应回 output（缺省折算为 json）: %v", v["output"])
	}
	inv, _ := v["invoke"].(map[string]any)
	if inv == nil || !strings.Contains(fmt.Sprint(inv["path"]), "/tools/glm/image") {
		t.Fatalf("应给出调用路径: %v", v["invoke"])
	}
	if !strings.Contains(fmt.Sprint(inv["curl"]), "POST") {
		t.Fatalf("应给出 curl 示例: %v", inv)
	}
}

// GET /tools/<plugin>：只列**该插件**且**已启用**的工具。
func TestPluginTools(t *testing.T) {
	h, _ := newHandler()
	w := do(h, http.MethodGet, "/tools/glm", "")
	if w.Code != 200 {
		t.Fatalf("应 200，实际 %d", w.Code)
	}
	var v struct {
		PluginID string `json:"plugin_id"`
		Tools    []Tool `json:"tools"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &v); err != nil {
		t.Fatalf("不是 JSON: %v", err)
	}
	if v.PluginID != "glm" || len(v.Tools) != 1 || v.Tools[0].ToolID != "image" {
		t.Fatalf("应只有 image（secret 未启用不可见）: %+v", v)
	}
	// 未知插件
	if w := do(h, http.MethodGet, "/tools/nosuch", ""); w.Code != 404 {
		t.Fatalf("未知插件应 404，实际 %d", w.Code)
	}
}

// 错误映射：not_supported → 501，body 带 ok:false + error。
func TestInvokeError(t *testing.T) {
	h, f := newHandler()
	f.err = &rpc.RPCError{Kind: "not_supported", Scope: "channel", Message: "未实现的工具"}
	w := do(h, http.MethodPost, "/tools/glm/image", `{}`)
	if w.Code != http.StatusNotImplemented {
		t.Fatalf("not_supported 应 501，实际 %d", w.Code)
	}
	var e map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &e)
	if e["ok"] != false || !strings.Contains(e["error"].(string), "未实现") {
		t.Fatalf("错误体不对: %s", w.Body.String())
	}
}

// 坏 JSON 请求体 → 400。
func TestInvokeBadBody(t *testing.T) {
	h, _ := newHandler()
	w := do(h, http.MethodPost, "/tools/glm/image", `{not json`)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("坏 body 应 400，实际 %d", w.Code)
	}
}
