// Package tools 是 gateway 的插件工具总线（agent-facing，W3-61 技能注入）。
//
// 端点（第 4 个顶层 location，区别于 /v1 的模型 API 与 /gw 的管理面）：
//
//	GET  /tools                       → 启用工具的目录（JSON）
//	GET  /tools/<plugin>/<tool>       → 单工具手册（描述 + 参数 Schema + 调用示例）
//	POST /tools/<plugin>/<tool>       → 执行（body {"params":{...}}）
//
// 全部经 stdio IPC 调 core（tools.list / tools.invoke），**不绕 HTTP 回环**（W3-62）。
// 鉴权：只受 hostCheck（默认回环）保护。**不引入第三套令牌**（W3-69：skill_token 已否决）——
// agent 与本程序同机走回环即可；跨机请用隧道，不要把 gateway 暴露到 0.0.0.0。
package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"wild-work3/main/protocol/jsonl"
	"wild-work3/main/protocol/rpc"
)

// invoker 是 tools 需要的 IPC 最小面（便于测试注入假实现）；ipc.CoreIPC 隐式满足。
type invoker interface {
	Invoke(ctx context.Context, method string, params any) (jsonl.Msg, error)
}

// Handler 工具总线 handler，持有 core IPC 客户端。
type Handler struct {
	IPC invoker
}

// Tool 是 /tools 目录项（镜像 core 的 api.ToolView，网关侧只取所需字段）。
type Tool struct {
	PluginID        string          `json:"plugin_id"`
	ToolID          string          `json:"tool_id"`
	Description     string          `json:"description"`
	Params          json.RawMessage `json:"params,omitempty"`
	Method          string          `json:"method"`           // 实际调用的控制面方法
	Output          string          `json:"output,omitempty"` // json | text（空 = json）
	TimeoutSeconds  int             `json:"timeout_seconds,omitempty"`
	Enabled         bool            `json:"enabled"`
	AccountRequired bool            `json:"account_required,omitempty"`
}

// Routes 注册 /tools/* 路由。
func (h *Handler) Routes(mux *http.ServeMux) {
	mux.HandleFunc("/tools", h.catalog)
	mux.HandleFunc("/tools/", h.dispatch)
}

// list 经 IPC 取全量工具（含启用状态）。失败返回空表（调用方按「无工具」处理）。
func (h *Handler) list(ctx context.Context) []Tool {
	res, err := h.IPC.Invoke(ctx, "tools.list", nil)
	if err != nil {
		return nil
	}
	var out []Tool
	_ = json.Unmarshal(res.Result, &out)
	return out
}

// find 按 plugin/tool 定位一个**已启用**工具；nil = 不存在或未启用。
func (h *Handler) find(ctx context.Context, pluginID, toolID string) *Tool {
	list := h.list(ctx)
	for i := range list {
		if list[i].PluginID == pluginID && list[i].ToolID == toolID && list[i].Enabled {
			return &list[i]
		}
	}
	return nil
}

// findAny 同 find 但**不要求已启用**（执行路径要拿它取超时与 output；禁用的仍交给 core 判定并记账）。
func (h *Handler) findAny(ctx context.Context, pluginID, toolID string) *Tool {
	list := h.list(ctx)
	for i := range list {
		if list[i].PluginID == pluginID && list[i].ToolID == toolID {
			return &list[i]
		}
	}
	return nil
}

// catalog 只列**启用**工具（agent 视角：禁用的不可见；全量含开关走 /core/tools 给面板）。
func (h *Handler) catalog(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var enabled []Tool
	for _, t := range h.list(r.Context()) {
		if t.Enabled {
			enabled = append(enabled, t)
		}
	}
	if enabled == nil {
		enabled = []Tool{}
	}
	writeJSON(w, enabled)
}

// dispatch 分发：
//
//	GET  /tools                     → 全部已启用工具目录
//	GET  /tools/<plugin>            → 该插件的已启用工具列表
//	GET  /tools/<plugin>/<tool>     → 工具详情（JSON：描述/参数 Schema/底层方法/调用方式）
//	POST /tools/<plugin>/<tool>     → 执行工具（body {"params":{...}}）
func (h *Handler) dispatch(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/tools/")
	segs := strings.Split(strings.Trim(rest, "/"), "/")
	switch {
	case len(segs) == 1 && segs[0] != "":
		if r.Method != http.MethodGet {
			writeErr(w, http.StatusMethodNotAllowed, "方法不允许（该路径只支持 GET）")
			return
		}
		h.pluginTools(w, r, segs[0])
	case len(segs) == 2 && segs[0] != "" && segs[1] != "":
		switch r.Method {
		case http.MethodGet:
			h.detail(w, r, segs[0], segs[1])
		case http.MethodPost:
			h.invoke(w, r, segs[0], segs[1])
		default:
			writeErr(w, http.StatusMethodNotAllowed, "方法不允许（GET 详情 / POST 执行）")
		}
	default:
		writeErr(w, http.StatusNotFound, "路径应为 /tools/<plugin_id> 或 /tools/<plugin_id>/<tool_id>")
	}
}

// pluginTools GET /tools/<plugin>：只回**已启用**的该插件工具（agent 视角，禁用的不可见）。
type pluginToolsView struct {
	PluginID string `json:"plugin_id"`
	Tools    []Tool `json:"tools"`
}

func (h *Handler) pluginTools(w http.ResponseWriter, r *http.Request, pluginID string) {
	all := h.list(r.Context())
	var out []Tool
	known := false
	for _, t := range all {
		if t.PluginID != pluginID {
			continue
		}
		known = true
		if t.Enabled {
			out = append(out, t)
		}
	}
	if !known {
		writeErr(w, http.StatusNotFound, "该插件没有已声明的工具: "+pluginID)
		return
	}
	if out == nil {
		out = []Tool{}
	}
	writeJSON(w, pluginToolsView{PluginID: pluginID, Tools: out})
}

// detail GET /tools/<plugin>/<tool>：工具详情（JSON）。
//
// 取代旧的 markdown “手册”——那个只能人看，机器拿不到参数 Schema；现在同一份字段既给人看
// 也给 agent 用。**不提供** /schema 子路径与 openapi.json（字段已在这份详情里）。
type toolDetailView struct {
	PluginID    string          `json:"plugin_id"`
	ToolID      string          `json:"tool_id"`
	Description string          `json:"description"`
	Method      string          `json:"method"`           // 底层控制面方法（审计/排障用）
	Params      json.RawMessage `json:"params,omitempty"` // 参数 JSON Schema
	Output      string          `json:"output"`           // json | text
	Timeout     int             `json:"timeout_seconds"`
	Invoke      invokeView      `json:"invoke"` // 怎么调用（机器可读，不需要再猜）
}

type invokeView struct {
	Method string            `json:"method"`
	Path   string            `json:"path"`
	Body   map[string]string `json:"body"`
	Curl   string            `json:"curl"`
}

func (h *Handler) detail(w http.ResponseWriter, r *http.Request, pluginID, toolID string) {
	t := h.find(r.Context(), pluginID, toolID)
	if t == nil {
		writeErr(w, http.StatusNotFound, fmt.Sprintf("工具未找到或未启用: %s/%s", pluginID, toolID))
		return
	}
	path := fmt.Sprintf("/tools/%s/%s", t.PluginID, t.ToolID)
	curl := "curl -sS "
	if t.TimeoutSeconds > 0 {
		curl += fmt.Sprintf("--max-time %d ", t.TimeoutSeconds)
	}
	curl += fmt.Sprintf("-X POST \"http://127.0.0.1:7863%s\" -H \"Content-Type: application/json\" -d '{...params...}'", path)
	writeJSON(w, toolDetailView{
		PluginID: t.PluginID, ToolID: t.ToolID, Description: t.Description,
		Method: t.Method, Params: t.Params, Output: orDefaultStr(t.Output, "json"),
		Timeout: t.TimeoutSeconds,
		Invoke:  invokeView{Method: http.MethodPost, Path: path, Body: map[string]string{"params": "object（见 params 的 Schema）"}, Curl: curl},
	})
}

// orDefaultStr 空串回落默认值（output 缺省是 json，W3-67）。
func orDefaultStr(s, def string) string {
	if s == "" {
		return def
	}
	return s
}

// invoke 执行一个工具并渲染结果。body 形如 {"params":{...}}；params 缺省为 null。
//
// 未启用/不存在的工具**也要记台账**：调用尝试本身就是审计对象（否则“被禁用的工具被反复敲”
// 在台账里完全看不见）。台账写入统一在 core 的 ToolExec 里，所以这里把未启用也转给 core，
// 由 core 回 403 并落账；只有「插件根本不存在」才在 gateway 直接 404（那种情况 core 也会记）。
func (h *Handler) invoke(w http.ResponseWriter, r *http.Request, pluginID, toolID string) {
	t := h.findAny(r.Context(), pluginID, toolID)
	var body struct {
		Params    json.RawMessage `json:"params"`
		ChannelID string          `json:"channel_id"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<20)).Decode(&body); err != nil && err != io.EOF {
		writeErr(w, http.StatusBadRequest, "请求体不是合法 JSON: "+err.Error())
		return
	}
	timeout := time.Duration(60) * time.Second
	if t != nil && t.TimeoutSeconds > 0 {
		timeout = time.Duration(t.TimeoutSeconds) * time.Second
	}
	ctx, cancel := context.WithTimeout(r.Context(), timeout+5*time.Second)
	defer cancel()
	res, err := h.IPC.Invoke(ctx, "tools.invoke", map[string]any{
		"plugin_id": pluginID, "tool_id": toolID, "params": body.Params, "channel_id": body.ChannelID,
	})
	if err != nil {
		writeErr(w, statusForKind(rpc.KindOf(err)), rpc.MessageOf(err))
		return
	}
	// 渲染：output=text 且 result 是 JSON 字符串 → 解包成纯文本；否则原样 JSON。
	// 注意默认值：空串等同 json（rpc 的 result 本就是 JSON，不做任何“猜”）。
	if t != nil && t.Output == "text" && len(res.Result) > 0 {
		var s string
		if json.Unmarshal(res.Result, &s) == nil {
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			_, _ = w.Write([]byte(s))
			return
		}
	}
	writeJSON(w, json.RawMessage(res.Result))
}

// statusForKind 把 errkind 映射成 HTTP 状态码（与 core 的 writeAbilityErr 同口径）。
func statusForKind(kind string) int {
	switch kind {
	case "not_supported":
		return http.StatusNotImplemented
	case "bad_params", "content_blocked", "passthrough", "prompt_too_long", "image_invalid", "model_blocked":
		return http.StatusBadRequest
	case "session_dead", "auth":
		return http.StatusUnauthorized
	case "soft_rate", "queued":
		return http.StatusTooManyRequests
	default:
		return http.StatusBadGateway
	}
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, code int, msg string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": msg})
}
