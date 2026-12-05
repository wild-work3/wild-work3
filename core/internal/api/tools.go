package api

// 插件工具总线（W3-66/W3-67）：/api/tools 列工具 + 开关，执行走 gateway 的 /tools/*（IPC 转发）。
//
// 设计要点：**只有一条执行路径**——`RT.Call(plugin, tool.Method, params)`。
// 工具不是一个新执行层，只是给既有控制面方法加一层元数据（描述 / 参数 Schema / 默认开关）。

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"time"

	"wild-work3/main/core/internal/config"
	"wild-work3/main/core/internal/runtime"
	"wild-work3/main/core/internal/stat"
	"wild-work3/main/protocol/errkind"
	"wild-work3/main/protocol/meta"
	"wild-work3/main/protocol/rpc"
)

// ToolView 是 /api/tools 列表项（供 agent-hook 设置页与 gateway 对表）。Enabled 是**有效开关**：
// 显式配置（core.tools）优先，缺键回落 manifest 的 default_enabled（默认关）。
type ToolView struct {
	PluginID        string          `json:"plugin_id"`
	ToolID          string          `json:"tool_id"`
	Description     string          `json:"description"`
	Params          json.RawMessage `json:"params,omitempty"`
	Method          string          `json:"method"`           // 实际调用的控制面方法（展示/审计用）
	Output          string          `json:"output,omitempty"` // json | text（空 = json）
	TimeoutSeconds  int             `json:"timeout_seconds,omitempty"`
	DefaultEnabled  bool            `json:"default_enabled"` // 旧客户端兼容
	EnablePolicy    string          `json:"enable_policy"`
	Enabled         bool            `json:"enabled"`
	AccountRequired bool            `json:"account_required,omitempty"`
}

// toolsView 聚合所有已安装插件 manifest.tools 与 config.Tools 的启用状态。
// 顺序稳定：按 plugin_id 再按 tool_id 字典序（便于 UI 渲染与对表）。
func (s *Server) toolsView() []ToolView {
	cfg := s.Store.Get()
	enabled := cfg.Tools
	out := make([]ToolView, 0)
	for _, p := range s.RT.Plugins() {
		for _, t := range p.Met.Tools {
			policy := t.EffectiveEnablePolicy()
			on := policy != meta.ToolRequiredDefaultOff
			if v, ok := enabled[p.Met.ID+"/"+t.ID]; ok && policy != meta.ToolRequired {
				on = v
			}
			out = append(out, ToolView{
				PluginID: p.Met.ID, ToolID: t.ID, Description: t.Description,
				Params: t.Params, Method: t.Method, Output: t.Output,
				TimeoutSeconds: t.TimeoutSeconds,
				DefaultEnabled: t.DefaultEnabled, EnablePolicy: policy, Enabled: on, AccountRequired: t.AccountRequired,
			})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].PluginID != out[j].PluginID {
			return out[i].PluginID < out[j].PluginID
		}
		return out[i].ToolID < out[j].ToolID
	})
	return out
}

// tools 列出全部工具与启用状态（GET /api/tools；gateway 反代成 /core/tools）。
func (s *Server) tools(w http.ResponseWriter, r *http.Request) error {
	writeJSON(w, s.toolsView())
	return nil
}

// ToolsList 是 toolsView 的导出包装（供 main 包的 IPC handler tools.list 复用）。
func (s *Server) ToolsList() []ToolView { return s.toolsView() }

// toolsConfig 切换单个工具的启用开关（PUT /api/tools/config）。
// body: {"plugin_id":"glm","tool_id":"image","enabled":true}；写 core.tools 段并落盘。
func (s *Server) toolsConfig(w http.ResponseWriter, r *http.Request) error {
	var req struct {
		PluginID string `json:"plugin_id"`
		ToolID   string `json:"tool_id"`
		Enabled  bool   `json:"enabled"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
		return errf("请求体解析失败: %v", err)
	}
	if req.PluginID == "" || !meta.ValidToolID(req.ToolID) {
		return errf("参数非法：plugin_id 非空，tool_id 需匹配 ^[a-z][a-z0-9-]{1,40}$")
	}
	// 校验工具确实存在（不写幽灵开关）
	pl := s.RT.Plugin(req.PluginID)
	if pl == nil {
		return errf("插件未安装: %s", req.PluginID)
	}
	var tool *meta.Tool
	for i := range pl.Met.Tools {
		if pl.Met.Tools[i].ID == req.ToolID {
			tool = &pl.Met.Tools[i]
			break
		}
	}
	if tool == nil {
		return errf("插件 %s 未声明工具 %s", req.PluginID, req.ToolID)
	}
	if tool.EffectiveEnablePolicy() == meta.ToolRequired && !req.Enabled {
		return errf("工具 %s/%s 为 required，不可关闭", req.PluginID, req.ToolID)
	}
	if err := s.Store.Update(func(c *config.Config) error {
		if c.Tools == nil {
			c.Tools = map[string]bool{}
		}
		c.Tools[req.PluginID+"/"+req.ToolID] = req.Enabled
		return nil
	}); err != nil {
		return err
	}
	writeJSON(w, map[string]any{"ok": true, "enabled": req.Enabled})
	return nil
}

// ToolExec 执行一个插件工具（RR，非流式）。返回插件回写的 result 原始 JSON；错误走 abilityErr。
//
// 账号型工具绑定渠道实例，由 core 注入配置和插件侧 uid；非账号工具不改参数。
//
// 执行只有一条路径：method 必须在 capabilities.control 里，然后 `RT.Call`——
// 于是并发配额、BatchGap、超时、errkind 分类、trace 全部自动继承。
//
// 每次调用（含失败）都写一条台账到 `<stats>/tool@<day>.jsonl`（W3-66 §9）；
// 只记字节数与摘要，不落 params/result 原文（里面可能有用户数据）。
func (s *Server) ToolExec(ctx context.Context, pluginID, toolID string, params json.RawMessage, channelIDs ...string) (json.RawMessage, error) {
	start := time.Now()
	rec := stat.ToolRecord{PluginID: pluginID, ToolID: toolID, ParamsLen: len(params), Source: "api"}
	record := func(ok bool, method, kind, msg string, resLen int) {
		rec.OK, rec.Method, rec.ErrKind, rec.Message, rec.ResultLen = ok, method, kind, msg, resLen
		rec.TimeMs = time.Since(start).Milliseconds()
		if s.Stat != nil {
			s.Stat.AppendTool(rec)
		}
	}

	pl := s.RT.Plugin(pluginID)
	if pl == nil {
		record(false, "", errkind.NotFound, "插件未安装: "+pluginID, 0)
		return nil, &abilityErr{code: http.StatusNotFound, kind: errkind.NotFound, scope: errkind.ScopeChannel, msg: "插件未安装: " + pluginID}
	}
	var t *meta.Tool
	for i := range pl.Met.Tools {
		if pl.Met.Tools[i].ID == toolID {
			t = &pl.Met.Tools[i]
			break
		}
	}
	if t == nil {
		record(false, "", errkind.NotFound, fmt.Sprintf("插件 %s 未声明工具 %s", pluginID, toolID), 0)
		return nil, &abilityErr{code: http.StatusNotFound, kind: errkind.NotFound, scope: errkind.ScopeChannel, msg: fmt.Sprintf("插件 %s 未声明工具 %s", pluginID, toolID)}
	}
	// 有效开关：显式配置优先，缺键回落 default_enabled（默认关）
	policy := t.EffectiveEnablePolicy()
	on := policy != meta.ToolRequiredDefaultOff
	if v, ok := s.Store.Get().Tools[pluginID+"/"+toolID]; ok && policy != meta.ToolRequired {
		on = v
	}
	if !on {
		record(false, t.Method, errkind.NotSupported, "工具未启用", 0)
		return nil, &abilityErr{code: http.StatusForbidden, kind: errkind.NotSupported, scope: errkind.ScopeChannel, msg: fmt.Sprintf("工具未启用: %s/%s（请在面板里开启）", pluginID, toolID)}
	}
	// 业务参数（JSON 对象；缺省空）
	var pm map[string]any
	if len(params) > 0 {
		if err := json.Unmarshal(params, &pm); err != nil {
			record(false, t.Method, errkind.BadParams, "params 不是合法 JSON 对象", 0)
			return nil, &abilityErr{code: http.StatusBadRequest, kind: errkind.BadParams, scope: errkind.ScopeRequest, msg: "params 不是合法 JSON 对象: " + err.Error()}
		}
	}
	if t.AccountRequired {
		channelID := ""
		if len(channelIDs) > 0 {
			channelID = channelIDs[0]
		}
		cfg := s.Store.Get()
		var channels []*config.ChannelConfig
		for _, ch := range cfg.Channels {
			if ch.PluginID == pluginID && ch.Enabled {
				channels = append(channels, ch)
			}
		}
		// 显式插件凭据优先于渠道推断；两套身份互不冒充。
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
			auths := make([]*config.PluginAuth, 0)
			for _, a := range cfg.PluginAuths {
				if a.PluginID == pluginID {
					auths = append(auths, a)
				}
			}
			// Explicit selection is accepted only as a stored identifier, never as arbitrary caller-supplied uid.
			var chosen *config.PluginAuth
			for _, a := range auths {
				if requested == a.UID {
					chosen = a
					break
				}
			}
			if requested != "" && chosen == nil {
				return nil, &abilityErr{code: 400, kind: errkind.BadParams, scope: errkind.ScopeRequest, msg: "未知插件凭据"}
			}
			if chosen == nil && len(auths) == 1 {
				chosen = auths[0]
			}
			if chosen == nil {
				return nil, &abilityErr{code: 400, kind: errkind.BadParams, scope: errkind.ScopeRequest, msg: "请指定已保存的插件凭据 uid"}
			}
			if pm == nil {
				pm = map[string]any{}
			}
			pm["uid"] = chosen.UID
			pm["config"] = map[string]any{}
		} else {
			if channelID == "" {
				return nil, &abilityErr{code: 400, kind: errkind.BadParams, scope: errkind.ScopeRequest, msg: "账号工具需要 channel_id（多渠道时不可推断）"}
			}
			ch := s.Store.Channel(channelID)
			if ch == nil || ch.PluginID != pluginID || !ch.Enabled {
				return nil, &abilityErr{code: 400, kind: errkind.BadParams, scope: errkind.ScopeRequest, msg: "channel_id 不属于该插件的可用渠道: " + channelID}
			}
			acct := s.Pool.PickRecent(channelID)
			if acct == nil {
				return nil, &abilityErr{code: 404, kind: errkind.NotFound, scope: errkind.ScopeChannel, msg: "渠道没有可用账号: " + channelID}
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
			// Only successful calls update recency, never attempted selections.
			defer func() {
				if rec.OK {
					s.Pool.NoteSuccess(acct.UID, channelID)
				}
			}()
		}
	}
	// 超时：工具声明优先，缺省用控制面默认（30s）；非对话量级。
	timeout := time.Duration(t.TimeoutSeconds) * time.Second
	if timeout <= 0 {
		timeout = runtime.DefaultTimeout
	}
	tctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	// 能力级一致性：没声明的能力不能凭空变成工具（未声明 → not_supported，不罚号不冷却）。
	if !pl.Met.Capabilities.HasControl(t.Method) {
		record(false, t.Method, errkind.NotSupported, "插件未声明能力 "+t.Method, 0)
		return nil, &abilityErr{code: http.StatusNotImplemented, kind: errkind.NotSupported, scope: errkind.ScopeChannel,
			msg: fmt.Sprintf("插件 %s 未声明能力 %s", pl.Met.ID, t.Method)}
	}
	res, err := s.RT.Call(tctx, pl.Met.ID, t.Method, pm)
	if err != nil {
		// kind 原样上抛（session_dead/auth → 401、soft_rate/queued → 429…），不要压成 client。
		record(false, t.Method, rpc.KindOf(err), rpc.MessageOf(err), 0)
		return nil, &abilityErr{code: http.StatusBadGateway, kind: errkind.Kind(rpc.KindOf(err)), scope: errkind.ScopeChannel, msg: rpc.MessageOf(err)}
	}
	record(true, t.Method, "", "", len(res.Result))
	return res.Result, nil
}

// toolsLog 是工具调用台账视图（GET /api/tools/log）：汇总 + 最近 N 条。
//
// 参数：days（缺省 7，与流水保留窗口一致）、limit（缺省 50，最近多少条）。
func (s *Server) toolsLog(w http.ResponseWriter, r *http.Request) error {
	days := atoiDefault(r.URL.Query().Get("days"), 7)
	limit := atoiDefault(r.URL.Query().Get("limit"), 50)
	if s.Stat == nil {
		writeJSON(w, map[string]any{"days": days, "total": 0, "by_tool": []any{}, "by_plugin": []any{}, "recent": []any{}})
		return nil
	}
	sum := s.Stat.SummarizeTools(days)
	recent := s.Stat.QueryTools(days, limit)
	if recent == nil {
		recent = []stat.ToolRecord{}
	}
	if sum.ByTool == nil {
		sum.ByTool = []stat.ToolStat{}
	}
	if sum.ByPlugin == nil {
		sum.ByPlugin = []stat.ToolStat{}
	}
	writeJSON(w, map[string]any{
		"days": sum.Days, "total": sum.Total, "ok": sum.OK, "failed": sum.Failed, "avg_ms": sum.AvgMs,
		"by_tool": sum.ByTool, "by_plugin": sum.ByPlugin, "recent": recent,
	})
	return nil
}
