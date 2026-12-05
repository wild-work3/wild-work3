package api

// /api/tools 列表与开关的回归（P1：插件工具总线）。

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"wild-work3/main/core/internal/config"
	"wild-work3/main/core/internal/pool"
	"wild-work3/main/core/internal/runtime"
	"wild-work3/main/protocol/authflow"
	"wild-work3/main/protocol/errkind"
	"wild-work3/main/protocol/meta"
)

func newToolsServer(t *testing.T) *Server {
	t.Helper()
	st, err := config.OpenFile(filepath.Join(t.TempDir(), "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	rt := runtime.New(t.TempDir(), t.TempDir())
	rt.Register(&runtime.Plugin{Met: meta.Manifest{ID: "glm", Tools: []meta.Tool{
		{ID: "image", Description: "生图", Method: "images.generate", EnablePolicy: meta.ToolRequiredDefaultOff},
		{ID: "must", Description: "必需", Method: "accounts.list", EnablePolicy: meta.ToolRequired},
		{ID: "conv-list", Description: "列会话", Method: "accounts.list", DefaultEnabled: true},
	}}})
	rt.Register(&runtime.Plugin{Met: meta.Manifest{ID: "agent"}})
	return &Server{Store: st, RT: rt, Pool: pool.New(time.Second, time.Second)}
}

// 有效开关 = 显式配置优先，缺键回落 default_enabled（默认关）。
func TestToolsView(t *testing.T) {
	s := newToolsServer(t)
	v := s.toolsView()
	if len(v) != 3 {
		t.Fatalf("工具数应为 3，实际 %d", len(v))
	}
	// 排序稳定：conv-list 在 image 之前
	if v[0].ToolID != "conv-list" || v[1].ToolID != "image" {
		t.Fatalf("排序不对: %+v", v)
	}
	// default_enabled=true 的 conv-list 默认开，image 默认关
	if !v[0].Enabled || v[0].DefaultEnabled != true {
		t.Errorf("conv-list 应默认开: %+v", v[0])
	}
	if v[1].Enabled || v[1].EnablePolicy != meta.ToolRequiredDefaultOff {
		t.Errorf("image 应默认关: %+v", v[1])
	}
	if !v[2].Enabled || v[2].EnablePolicy != meta.ToolRequired {
		t.Errorf("required 应始终开启: %+v", v[2])
	}
	// method 透出（代替旧的 exec_kind：只有一个形态了，展示"实际调哪个方法"更有用）
	if v[0].Method != "accounts.list" || v[1].Method != "images.generate" {
		t.Errorf("method 不对: %+v %+v", v[0], v[1])
	}
}

// 开关写 core.tools 段并落盘；幽灵工具/非法 id 拒写。
func TestToolsConfig(t *testing.T) {
	s := newToolsServer(t)

	// 开启 image（显式覆盖 default_enabled=false）
	req := httptest.NewRequest(http.MethodPut, "/api/tools/config",
		strings.NewReader(`{"plugin_id":"glm","tool_id":"image","enabled":true}`))
	rec := httptest.NewRecorder()
	if err := s.toolsConfig(rec, req); err != nil {
		t.Fatalf("开启失败: %v", err)
	}
	if !s.toolsView()[1].Enabled {
		t.Fatal("image 应已开启")
	}
	// 落盘：重读配置仍在
	cfg := s.Store.Get()
	if !cfg.Tools["glm/image"] {
		t.Fatal("core.tools[\"glm/image\"] 未落盘")
	}

	// required 不允许关闭，且旧配置中 false 也不能覆盖。
	badRequired := httptest.NewRequest(http.MethodPut, "/api/tools/config",
		strings.NewReader(`{"plugin_id":"glm","tool_id":"must","enabled":false}`))
	if err := s.toolsConfig(httptest.NewRecorder(), badRequired); err == nil || !strings.Contains(err.Error(), "不可关闭") {
		t.Fatalf("required 应拒绝关闭: %v", err)
	}
	if err := s.Store.Update(func(c *config.Config) error { c.Tools["glm/must"] = false; return nil }); err != nil {
		t.Fatal(err)
	}
	if !s.toolsView()[2].Enabled {
		t.Fatal("required 不应被旧配置关闭")
	}

	// 幽灵工具拒写
	bad := httptest.NewRequest(http.MethodPut, "/api/tools/config",
		strings.NewReader(`{"plugin_id":"glm","tool_id":"no-such","enabled":true}`))
	if err := s.toolsConfig(httptest.NewRecorder(), bad); err == nil || !strings.Contains(err.Error(), "未声明工具") {
		t.Fatalf("幽灵工具应拒: %v", err)
	}
	// 非法 tool_id 拒写
	badID := httptest.NewRequest(http.MethodPut, "/api/tools/config",
		strings.NewReader(`{"plugin_id":"glm","tool_id":"Bad_ID","enabled":true}`))
	if err := s.toolsConfig(httptest.NewRecorder(), badID); err == nil || !strings.Contains(err.Error(), "参数非法") {
		t.Fatalf("非法 id 应拒: %v", err)
	}
}

// GET /api/tools 走 HTTP 面（get 包装 + JSON 形状）。
func TestToolsHTTP(t *testing.T) {
	s := newToolsServer(t)
	req := httptest.NewRequest(http.MethodGet, "/api/tools", nil)
	rec := httptest.NewRecorder()
	h := s.get(s.tools)
	h(rec, req)
	var out []ToolView
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("响应不是数组: %v（body=%s）", err, rec.Body.String())
	}
	if len(out) != 3 {
		t.Fatalf("应列 3 个工具，实际 %d", len(out))
	}
}

// ToolExec 的错误归类：kind 必须原样上抛（不得压成 client/502）。
func TestAccountToolChannelSelection(t *testing.T) {
	s := newToolsServer(t)
	s.RT.Register(&runtime.Plugin{Met: meta.Manifest{ID: "acct", Capabilities: meta.Capabilities{Control: []string{"accounts.list"}}, Tools: []meta.Tool{{ID: "lookup", Description: "lookup", Method: "accounts.list", DefaultEnabled: true, AccountRequired: true}}}})
	if err := s.Store.Update(func(c *config.Config) error {
		c.Channels = []*config.ChannelConfig{{ID: "a", PluginID: "acct", Enabled: true}, {ID: "b", PluginID: "acct", Enabled: true}}
		c.Accounts = []*config.Account{{UID: "one@a", RemoteUID: "one", ChannelID: "a"}, {UID: "two@a", RemoteUID: "two", ChannelID: "a"}}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	s.Pool.Upsert(pool.Entry{UID: "one@a", ChannelID: "a"})
	s.Pool.Upsert(pool.Entry{UID: "two@a", ChannelID: "a"})
	if _, err := s.ToolExec(context.Background(), "acct", "lookup", nil); err == nil || !strings.Contains(err.Error(), "channel_id") {
		t.Fatalf("ambiguous: %v", err)
	}
	if _, err := s.ToolExec(context.Background(), "acct", "lookup", nil, "other"); err == nil {
		t.Fatal("foreign channel accepted")
	}
	if got := s.Pool.PickRecent("a").UID; got != "one@a" {
		t.Fatal(got)
	}
	s.Pool.NoteSuccess("two@a", "a")
	if got := s.Pool.PickRecent("a").UID; got != "two@a" {
		t.Fatal(got)
	}
	s.Pool.Cooldown("two@a", "", pool.CoolDead)
	if got := s.Pool.PickRecent("a").UID; got != "one@a" {
		t.Fatal(got)
	}
}

func TestPluginCredentialSelection(t *testing.T) {
	s := newToolsServer(t)
	s.RT.Register(&runtime.Plugin{Met: meta.Manifest{ID: "acct", Capabilities: meta.Capabilities{Control: []string{"accounts.list"}}, Tools: []meta.Tool{{ID: "lookup", Method: "accounts.list", DefaultEnabled: true, AccountRequired: true}}}})
	if err := s.upsertPluginAuth("acct", &authflow.Account{AuthFile: "first", Nickname: "First"}); err != nil {
		t.Fatal(err)
	}
	if len(s.Store.Get().Accounts) != 0 || s.Pool.PickRecent("acct") != nil {
		t.Fatal("plugin auth leaked into channel pool")
	}
	if _, err := s.ToolExec(context.Background(), "acct", "lookup", json.RawMessage(`{"uid":"forged"}`)); err == nil || !strings.Contains(err.Error(), "未知插件凭据") {
		t.Fatalf("forged uid: %v", err)
	}
	if err := s.upsertPluginAuth("acct", &authflow.Account{AuthFile: "second"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ToolExec(context.Background(), "acct", "lookup", nil); err == nil || !strings.Contains(err.Error(), "uid") {
		t.Fatalf("ambiguous: %v", err)
	}
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, httptest.NewRequest("GET", "/api/plugin-auths?plugin_id=acct", nil))
	var got []config.PluginAuth
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || len(got) != 2 {
		t.Fatalf("list: %s %v", rec.Body.String(), err)
	}
}

func TestToolExecKindPassthrough(t *testing.T) {
	if got := errkind.Kind("session_dead"); got != errkind.SessionDead {
		t.Fatalf("errkind 常量不一致: %q", got)
	}
	// 未声明能力的异常必须不可轮换（否则会被 core 误判成“换号重试”）。
	if errkind.Rotatable(errkind.NotSupported) {
		t.Error("not_supported 必须不可轮换")
	}
}

// ToolExec 的校验分支（不打真实插件）：插件未装 / 工具未声明 / 未启用 / 能力未声明。
func TestToolExecValidation(t *testing.T) {
	s := newToolsServer(t)
	ctx := context.Background()

	// 插件未装
	if _, err := s.ToolExec(ctx, "nope", "x", nil); err == nil || !strings.Contains(err.Error(), "插件未安装") {
		t.Errorf("插件未装应报错: %v", err)
	}
	// 不存在
	if _, err := s.ToolExec(ctx, "glm", "no-such", nil); err == nil || !strings.Contains(err.Error(), "未声明工具") {
		t.Errorf("不存在应报错: %v", err)
	}
	// 默认关（image 未启用）
	if _, err := s.ToolExec(ctx, "glm", "image", nil); err == nil || !strings.Contains(err.Error(), "未启用") {
		t.Errorf("默认关应报错: %v", err)
	}
	// 声明了工具但能力未声明 → not_supported（不罚号不冷却），不是 not_found
	s.RT.Register(&runtime.Plugin{Met: meta.Manifest{ID: "x", Tools: []meta.Tool{
		{ID: "ghost", Description: "d", Method: "no.such.method", DefaultEnabled: true},
	}}})
	_, err := s.ToolExec(ctx, "x", "ghost", nil)
	if err == nil || !strings.Contains(err.Error(), "未声明能力") {
		t.Fatalf("未声明能力应报错: %v", err)
	}
	ae, ok := err.(*abilityErr)
	if !ok {
		t.Fatalf("错误应是 abilityErr，实际 %T", err)
	}
	if ae.kind != errkind.NotSupported {
		t.Errorf("kind 应为 not_supported（可换号会误冷却），实际 %q", ae.kind)
	}
}
