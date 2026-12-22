package api

// 插件内部回环 API（W3-95）：只给插件（尤其 agent-hook）用，不经 /api 暴露给浏览器。
//
// gateway 的 /core/* 反代只会剥前缀拼成 /api/*，所以 /internal/* 不会被反代到；
// 仅 core 回环监听可直达（默认 127.0.0.1）。插件通过 core 注入的 WW3_CORE_URL 访问。

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"wild-work3/main/core/internal/config"
	"wild-work3/main/core/internal/runtime"
	"wild-work3/main/protocol/errkind"
	"wild-work3/main/protocol/jsonl"
	"wild-work3/main/protocol/meta"
	"wild-work3/main/protocol/rpc"
)

// internalPlugins GET /internal/plugins：聚合全部已安装插件的 manifest（含 tools）。
func (s *Server) internalPlugins(w http.ResponseWriter, r *http.Request) error {
	type item struct {
		PluginID  string        `json:"plugin_id"`
		Manifest  meta.Manifest `json:"manifest"`
		Installed bool          `json:"installed"`
	}
	out := make([]item, 0, len(s.RT.Plugins()))
	for _, p := range s.RT.Plugins() {
		out = append(out, item{PluginID: p.Met.ID, Manifest: p.Met, Installed: true})
	}
	writeJSON(w, out)
	return nil
}

// internalToolExec POST /internal/tool-exec：按 W3-96 以普通 CLI 方式执行插件工具。
//
// body: {plugin_id, tool_id, args:[...], channel_id?, account_required?}
// 与 /internal/invoke 的区别：不碰 JSONL call 协议，core 只是「按 agent-hook 的指令
// spawn 正确的插件 CLI 并传转换后的参数」：
//   - 选号/注入与工具方法调用同一套逻辑（injectAccount），但注入的是 CLI 上下文：
//     --auth <uid>、--config <渠道有效配置 JSON>、--proxy <备用通道>；
//   - 不感知工具参数语义/文件参数（那些归 agent-hook）；
//   - 返回 {exit_code,stdout,stderr,timed_out,duration_ms}。
func (s *Server) internalToolExec(w http.ResponseWriter, r *http.Request) error {
	var req struct {
		PluginID        string   `json:"plugin_id"`
		ToolID          string   `json:"tool_id"`
		Args            []string `json:"args"`
		ChannelID       string   `json:"channel_id"`
		AccountRequired bool     `json:"account_required"`
		TimeoutSeconds  int      `json:"timeout_seconds"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 40<<20)).Decode(&req); err != nil {
		return errf("请求体解析失败: %v", err)
	}
	if req.PluginID == "" || req.ToolID == "" {
		return errf("plugin_id 与 tool_id 必填")
	}
	res, err := s.ExecTool(r.Context(), req.PluginID, req.ToolID, req.Args, req.ChannelID, req.AccountRequired, time.Duration(req.TimeoutSeconds)*time.Second)
	if err != nil {
		if ae, ok := AsAbilityErr(err); ok {
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.WriteHeader(ae.Code)
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": ae.Msg, "kind": ae.Kind, "scope": ae.Scope})
			return nil
		}
		return err
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(res)
	return nil
}

// ExecTool 是 internalToolExec 的核心：选号 + 注入 CLI 上下文 + spawn 插件 tool 命令。
// 不感知工具 id/开关/台账（那些归 agent-hook）；工具 id 原样作为 --command 传给插件。
func (s *Server) ExecTool(ctx context.Context, pluginID, toolID string, args []string, channelID string, accountRequired bool, timeout time.Duration) (*runtime.ToolExecResult, error) {
	pl := s.RT.Plugin(pluginID)
	if pl == nil {
		return nil, &abilityErr{code: http.StatusNotFound, kind: errkind.NotFound, scope: errkind.ScopeChannel, msg: "插件未安装: " + pluginID}
	}
	// 工具必须已声明（manifest.tools[].id），否则是调用方错误。
	declared := false
	for _, t := range pl.Met.Tools {
		if t.ID == toolID {
			declared = true
			break
		}
	}
	if !declared {
		return nil, &abilityErr{code: http.StatusNotFound, kind: errkind.NotFound, scope: errkind.ScopeRequest, msg: fmt.Sprintf("插件 %s 未声明工具 %s", pluginID, toolID)}
	}
	opts := runtime.ToolExecOptions{Command: toolID, Args: args, Timeout: timeout}
	if accountRequired {
		auth, cfg, err := s.selectToolAccount(pluginID, channelID)
		if err != nil {
			return nil, err
		}
		opts.Auth = auth
		opts.Config = cfg
		stack := s.Store.Get()
		if stack.ProxyEnabled && strings.TrimSpace(stack.Proxy) != "" {
			// 渠道自己显式配了 proxy 时，配置 JSON 里已有；不再重复注入 --proxy。
			var probe map[string]any
			if json.Unmarshal([]byte(cfg), &probe) == nil {
				if v, _ := probe["proxy"].(string); strings.TrimSpace(v) == "" {
					opts.Proxy = strings.TrimSpace(stack.Proxy)
				}
			} else {
				opts.Proxy = strings.TrimSpace(stack.Proxy)
			}
		}
	}
	return s.RT.RunTool(ctx, pluginID, opts)
}

// selectToolAccount 复用 injectAccount 的选号规则，返回插件侧 uid（--auth 值）与有效配置 JSON（--config 值）。
func (s *Server) selectToolAccount(pluginID, channelID string) (auth, cfg string, err error) {
	pm := map[string]any{}
	if err := s.injectAccount(pluginID, channelID, pm); err != nil {
		return "", "", err
	}
	auth, _ = pm["uid"].(string)
	if c, ok := pm["config"]; ok && c != nil {
		b, _ := json.Marshal(c)
		cfg = string(b)
	}
	return auth, cfg, nil
}

// internalInvoke POST /internal/invoke：通用插件方法调用（不做工具语义）。
//
// body: {plugin_id, method, params, channel_id?, account_required?}
// 只允许调用该插件 capabilities.control 里声明的方法。
// account_required=true 时沿用原 ToolExec 的选号/注入逻辑（uid、config）。
func (s *Server) internalInvoke(w http.ResponseWriter, r *http.Request) error {
	var req struct {
		PluginID        string          `json:"plugin_id"`
		Method          string          `json:"method"`
		Params          json.RawMessage `json:"params"`
		ChannelID       string          `json:"channel_id"`
		AccountRequired bool            `json:"account_required"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 40<<20)).Decode(&req); err != nil {
		return errf("请求体解析失败: %v", err)
	}
	if req.PluginID == "" || req.Method == "" {
		return errf("plugin_id 与 method 必填")
	}
	res, err := s.InvokePlugin(r.Context(), req.PluginID, req.Method, req.Params, req.ChannelID, req.AccountRequired)
	if err != nil {
		if ae, ok := AsAbilityErr(err); ok {
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.WriteHeader(ae.Code)
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": ae.Msg, "kind": ae.Kind, "scope": ae.Scope})
			return nil
		}
		return err
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_, _ = w.Write(res)
	return nil
}

// InvokePlugin 是 internalInvoke 的核心：通用插件控制面方法调用。
// 不感知工具 id / 开关 / 台账（那些归 agent-hook）；只做账号选择、配置注入、超时与错误分类。
func (s *Server) InvokePlugin(ctx context.Context, pluginID, method string, params json.RawMessage, channelID string, accountRequired bool) (json.RawMessage, error) {
	pl := s.RT.Plugin(pluginID)
	if pl == nil {
		return nil, &abilityErr{code: http.StatusNotFound, kind: errkind.NotFound, scope: errkind.ScopeChannel, msg: "插件未安装: " + pluginID}
	}
	if !pl.Met.Capabilities.HasControl(method) {
		return nil, &abilityErr{code: http.StatusNotImplemented, kind: errkind.NotSupported, scope: errkind.ScopeChannel,
			msg: fmt.Sprintf("插件 %s 未声明能力 %s", pl.Met.ID, method)}
	}
	var pm map[string]any
	if len(params) > 0 && string(params) != "null" {
		if err := json.Unmarshal(params, &pm); err != nil {
			return nil, &abilityErr{code: http.StatusBadRequest, kind: errkind.BadParams, scope: errkind.ScopeRequest, msg: "params 不是合法 JSON 对象: " + err.Error()}
		}
	}
	if accountRequired {
		if err := s.injectAccount(pl.Met.ID, channelID, pm); err != nil {
			return nil, err
		}
	}
	timeout := time.Duration(0)
	// 超时由调用方（agent-hook 的 HTTP 客户端）控制；这里用控制面默认，除非 ctx 已有 deadline。
	tctx := ctx
	var cancel context.CancelFunc
	if _, ok := ctx.Deadline(); !ok {
		tctx, cancel = context.WithTimeout(ctx, 300*time.Second)
		defer cancel()
	}
	_ = timeout
	res, err := s.RT.Call(tctx, pl.Met.ID, method, pm)
	if err != nil {
		return nil, &abilityErr{code: http.StatusBadGateway, kind: errkind.Kind(rpc.KindOf(err)), scope: errkind.ScopeChannel, msg: rpc.MessageOf(err)}
	}
	return res.Result, nil
}

// injectAccount 在 pm 中注入账号/配置（原 ToolExec 的账号选择逻辑，W3-87/W3-95）。
func (s *Server) injectAccount(pluginID, channelID string, pm map[string]any) error {
	cfg := s.Store.Get()
	var channels []*config.ChannelConfig
	for _, ch := range cfg.Channels {
		if ch.PluginID == pluginID && ch.Enabled {
			channels = append(channels, ch)
		}
	}
	requested, _ := pm["uid"].(string)
	pluginAuthSelected, pluginAuthCount := false, 0
	for _, a := range cfg.PluginAuths {
		if a.PluginID != pluginID {
			continue
		}
		pluginAuthCount++
		if requested != "" && a.UID == requested {
			pluginAuthSelected = true
		}
	}
	if channelID == "" && !pluginAuthSelected && len(channels) == 1 && requested == "" {
		channelID = channels[0].ID
	}
	if channelID == "" && (len(channels) == 0 || pluginAuthSelected || (pluginAuthCount > 0 && len(channels) != 1)) {
		var auths []*config.PluginAuth
		for _, a := range cfg.PluginAuths {
			if a.PluginID == pluginID {
				auths = append(auths, a)
			}
		}
		var chosen *config.PluginAuth
		for _, a := range auths {
			if requested == a.UID {
				chosen = a
				break
			}
		}
		if requested != "" && chosen == nil {
			return &abilityErr{code: 400, kind: errkind.BadParams, scope: errkind.ScopeRequest, msg: "未知插件凭据"}
		}
		if chosen == nil && len(auths) == 1 {
			chosen = auths[0]
		}
		if chosen == nil {
			return &abilityErr{code: 400, kind: errkind.BadParams, scope: errkind.ScopeRequest, msg: "请指定已保存的插件凭据 uid"}
		}
		if pm == nil {
			pm = map[string]any{}
		}
		pm["uid"] = chosen.UID
		pm["config"] = map[string]any{}
		return nil
	}
	if channelID == "" {
		return &abilityErr{code: 400, kind: errkind.BadParams, scope: errkind.ScopeRequest, msg: "账号工具需要 channel_id（多渠道时不可推断）"}
	}
	ch := s.Store.Channel(channelID)
	if ch == nil || ch.PluginID != pluginID || !ch.Enabled {
		return &abilityErr{code: 400, kind: errkind.BadParams, scope: errkind.ScopeRequest, msg: "channel_id 不属于该插件的可用渠道: " + channelID}
	}
	acct := s.Pool.PickRecent(channelID)
	if acct == nil {
		return &abilityErr{code: 404, kind: errkind.NotFound, scope: errkind.ScopeChannel, msg: "渠道没有可用账号: " + channelID}
	}
	remote := acct.UID
	for _, a := range cfg.Accounts {
		if a.UID == acct.UID {
			remote = orDefault(a.RemoteUID, a.UID)
			break
		}
	}
	if pm == nil {
		pm = map[string]any{}
	}
	pm["uid"] = remote
	pm["config"] = s.chCfg(ch)
	return nil
}

var _ = jsonl.RawMessage(nil)
