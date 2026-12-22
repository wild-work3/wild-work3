// UI 平台化装配：gateway 消费 core 的插件 Web 启动快照，管理插件 serve 进程，
// 提供 /gw/ui/* 端点并把 /ext/<id>/* 反代到插件的回环 serve。
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"
	"time"

	"wild-work3/main/gateway/internal/webproc"
	"wild-work3/main/protocol/meta"
)

// uiRT 汇集 gateway 侧的插件 Web 运行时依赖。
type uiRT struct {
	wpm              *webproc.Manager
	coreBase         func() string // 动态取 core 管理面地址（重启后可能变）
	webSnapshotReady atomic.Bool   // 首次成功同步 core 插件 Web 快照后才为 true
}

// pluginWebSpecs 是 core /api/plugins/web 的一条快照（exe/args 只经回环，不给浏览器）。
type pluginWebSpecs struct {
	ID         string           `json:"id"`
	Version    string           `json:"version"`
	UI         *meta.UI         `json:"ui"`
	HTTPRoutes []meta.HTTPRoute `json:"http_routes,omitempty"`
	Exe        string           `json:"exe"`
	Args       []string         `json:"args"`
	// Env 是 core 下发的额外环境变量（代理 W3-80 + WW3_CORE_URL W3-95）。
	// 面板拉上游（会话列表/历史）必须与对话走同一个出口。
	Env map[string]string `json:"env,omitempty"`
}

// refreshPluginWeb 从 core 拉最新插件 Web 快照并同步给 webproc 管理器。
// core 未就绪时返回错误（调用方退避重试），不改变现有状态。
func (u *uiRT) refreshPluginWeb() error {
	base := u.coreBase()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/api/plugins/web", nil)
	if err != nil {
		return err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("core 回 %d", resp.StatusCode)
	}
	var specs []pluginWebSpecs
	if err := json.NewDecoder(resp.Body).Decode(&specs); err != nil {
		return err
	}
	pls := make([]webproc.Plugin, 0, len(specs))
	for _, s := range specs {
		if (s.UI == nil || !s.UI.HasAny()) && len(s.HTTPRoutes) == 0 {
			continue
		}
		pls = append(pls, webproc.Plugin{ID: s.ID, Version: s.Version, UI: s.UI, HTTPRoutes: s.HTTPRoutes, Exe: s.Exe, Args: s.Args, Env: s.Env})
	}
	u.wpm.Sync(pls)
	u.webSnapshotReady.Store(true)
	return nil
}

// pluginWebLoop 后台维住插件 Web 启动快照：启动后重试到首次成功，之后定期兑底刷新。
// core 重启/插件装卸后由 ReloadFn 触发的异步 refresh 也会走这里；拉不到就保持现有快照。
func (u *uiRT) pluginWebLoop(ctx context.Context) {
	wait := 300 * time.Millisecond
	ready := false
	for {
		if err := u.refreshPluginWeb(); err == nil {
			ready = true
			wait = 300 * time.Millisecond
		} else {
			ready = false
			if wait *= 2; wait > 5*time.Second {
				wait = 5 * time.Second
			}
		}
		sel := 10 * time.Second
		if !ready {
			sel = wait
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(sel):
		}
	}
}

// ensurePluginWeb 按需启动插件 serve 并等就绪；返回反代目标（未就绪 nil）。
func (u *uiRT) ensurePluginWeb(ctx context.Context, id string) *url.URL {
	// 先尝试直接取（已 ready 命中会刷新保活时间）
	if t := u.wpm.Target(id); t != nil {
		return t
	}
	// 未就绪：触发启动（并发去重）。给一个有限超时，避免单个资源请求无限阻塞。
	_, err := u.wpm.Ensure(ctx, id, 10*time.Second)
	if err != nil {
		return nil
	}
	return u.wpm.Target(id)
}

// extTarget 供反代器调用：命中 /ext/<id>/* 时取目标并触发按需启动。
func (u *uiRT) extTarget(id string) *url.URL {
	return u.ensurePluginWeb(context.Background(), id)
}

// matchRoute 按 manifest.http_routes 匹配一个外部路径（W3-95，不触发启动）。
// 命中返回 (插件 ID, auth 模式)；prefix 匹配 path == prefix 或 path 以 prefix+"/" 开头。
func (u *uiRT) matchRoute(path string) (pluginID, auth string) {
	var bestLen int
	for _, p := range u.wpm.Plugins() {
		for _, r := range p.HTTPRoutes {
			if r.Prefix == "" || !strings.HasPrefix(path, r.Prefix) {
				continue
			}
			if len(path) > len(r.Prefix) && path[len(r.Prefix)] != '/' {
				continue
			}
			if len(r.Prefix) > bestLen {
				bestLen = len(r.Prefix)
				pluginID, auth = p.ID, r.Auth
			}
		}
	}
	return pluginID, auth
}

// routeTarget 匹配并确保插件 serve 已启动（命中时按需拉起）。
func (u *uiRT) routeTarget(path string) (pluginID string, target *url.URL, auth string) {
	pluginID, auth = u.matchRoute(path)
	if pluginID == "" {
		return "", nil, ""
	}
	return pluginID, u.ensurePluginWeb(context.Background(), pluginID), auth
}

// uiEnsureHandler POST /gw/ui/ensure {plugin_id} → 启动并返回端口/状态。
func (u *uiRT) uiEnsureHandler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			jsonErr(w, http.StatusMethodNotAllowed, "方法不允许")
			return
		}
		var body struct {
			PluginID string `json:"plugin_id"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body.PluginID == "" {
			jsonErr(w, http.StatusBadRequest, "plugin_id 必填")
			return
		}
		port, err := u.wpm.Ensure(r.Context(), body.PluginID, 10*time.Second)
		if err != nil {
			jsonErr(w, http.StatusBadGateway, err.Error())
			return
		}
		jsonOut(w, map[string]any{"ok": true, "plugin_id": body.PluginID, "state": string(webproc.StateReady), "port": port})
	}
}

// uiStatusHandler GET /gw/ui/status/{id} → 当前状态（宿主轮询加载态）。
func (u *uiRT) uiStatusHandler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id := r.URL.Path[len("/gw/ui/status/"):]
		if id == "" {
			jsonErr(w, http.StatusBadRequest, "缺少插件 ID")
			return
		}
		st := u.wpm.Status(id)
		jsonOut(w, map[string]any{
			"ok": true, "plugin_id": st.PluginID, "state": string(st.State),
			"gen": st.Gen, "port": st.Port, "error": st.Error,
		})
	}
}

// gatewayMainSlot / gatewaySettingsSlot 是 gateway 自身上报的标签（与 core/插件同形）。
func gatewayMainSlot() []meta.Slot {
	return []meta.Slot{{ID: "plugins", Title: "插件管理", Entry: "ui/plugins.html"}}
}
func gatewaySettingsSlot() []meta.Slot {
	return []meta.Slot{{ID: "gateway", Title: "基本", Entry: "ui/settings.html"}}
}

// coreSlotSpecs 是 core /api/ui/slots 的返回（同 meta.UI 形状）。
func (u *uiRT) coreSlotSpecs() (main []meta.Slot, settings []meta.Slot, err error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.coreBase()+"/api/ui/slots", nil)
	if err != nil {
		return nil, nil, err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, nil, fmt.Errorf("core 回 %d", resp.StatusCode)
	}
	var v meta.UI
	if err := json.NewDecoder(resp.Body).Decode(&v); err != nil {
		return nil, nil, err
	}
	return v.Main, v.Settings, nil
}

// uiLayoutHandler GET /gw/ui/layout → 宿主渲染导航所需的全部标签（按既定排序）。
//
// 主面板顺序：core(4) → gateway(1) → extensions（按插件 ID 字典序）。
// 设置面板顺序：gateway(1) → core(1) → extensions。
// 每个 slot 附带 owner（core/gateway/ext）与 iframe src 前缀；entry 已是相对路径，由前端拼。
func (u *uiRT) uiLayoutHandler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		type slotView struct {
			Owner  string `json:"owner"`
			Plugin string `json:"plugin"`
			SlotID string `json:"slot_id"`
			Title  string `json:"title"`
			Entry  string `json:"entry"`
			Prefix string `json:"prefix"` // iframe src 前缀：/core | /gw | /ext/<id>
		}
		mainOut := []slotView{}
		setOut := []slotView{}

		// core（拉不到就降级为空，但 core 未就绪时其它标签也基本不可用）
		cMain, cSet, coreErr := u.coreSlotSpecs()
		for _, s := range cMain {
			mainOut = append(mainOut, slotView{Owner: "core", SlotID: s.ID, Title: s.Title, Entry: s.Entry, Prefix: "/core"})
		}
		// gateway
		for _, s := range gatewayMainSlot() {
			mainOut = append(mainOut, slotView{Owner: "gateway", SlotID: s.ID, Title: s.Title, Entry: s.Entry, Prefix: "/gw"})
		}
		for _, s := range gatewaySettingsSlot() {
			setOut = append(setOut, slotView{Owner: "gateway", SlotID: s.ID, Title: s.Title, Entry: s.Entry, Prefix: "/gw"})
		}
		for _, s := range cSet {
			setOut = append(setOut, slotView{Owner: "core", SlotID: s.ID, Title: s.Title, Entry: s.Entry, Prefix: "/core"})
		}
		// extensions（webproc 快照按 ID 字典序；同一插件多 slot 保持 manifest 声明序）
		for _, p := range u.wpm.Plugins() {
			if p.UI == nil {
				continue
			}
			pfx := "/ext/" + p.ID
			for _, s := range p.UI.Main {
				mainOut = append(mainOut, slotView{Owner: "ext", Plugin: p.ID, SlotID: s.ID, Title: s.Title, Entry: s.Entry, Prefix: pfx})
			}
			for _, s := range p.UI.Settings {
				setOut = append(setOut, slotView{Owner: "ext", Plugin: p.ID, SlotID: s.ID, Title: s.Title, Entry: s.Entry, Prefix: pfx})
			}
		}
		jsonOut(w, map[string]any{"ok": true, "ready": coreErr == nil && u.webSnapshotReady.Load(), "main": mainOut, "settings": setOut})
	}
}
