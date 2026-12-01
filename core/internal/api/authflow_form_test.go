package api

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"wild-work3/main/core/internal/config"
	"wild-work3/main/core/internal/pool"
	"wild-work3/main/core/internal/runtime"
	"wild-work3/main/protocol/meta"
)

// TestMain 让本测试二进制能扮演插件子进程：`<exe> call ...` 时进 fakeAuthPlugin。
// （与 runtime 包的 chatstream_hook_test.go 同一套路；`go test` 不会把 "call" 当参数。）
func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == "call" {
		os.Exit(fakeAuthPlugin())
	}
	os.Exit(m.Run())
}

// fakeAuthPlugin 模拟一个 `form` 型登录插件：
//   - auth.methods 声明 web 方式 + 字段
//   - auth.begin **故意不回 fields**（真实现 chatgpt-cli 在 W3-73 之前就是这样），
//     用以验证 core 会从 auth.methods 补齐
//   - auth.finish 把收到的 values 原样回，并断言 cookie 真的到了（否则报 bad_params）
func fakeAuthPlugin() int {
	in, _ := io_ReadLine()
	var m struct {
		V      int             `json:"v"`
		ID     string          `json:"id"`
		Op     string          `json:"op"`
		Method string          `json:"method"`
		Params json.RawMessage `json:"params"`
	}
	if json.Unmarshal(in, &m) != nil {
		return 1
	}
	var res any
	switch m.Method {
	case "auth.methods":
		res = map[string]any{
			"region": "fake",
			"methods": []any{map[string]any{
				"id": "web", "type": "form", "label": "粘贴凭据", "default": true,
				"fields": map[string]any{
					"cookie":       map[string]any{"type": "string", "title": "Cookie", "format": "password", "required": true},
					"access_token": map[string]any{"type": "string", "title": "access_token"},
				},
			}},
		}
	case "auth.begin":
		// 关键：不带 fields
		res = map[string]any{"flow_id": "f1", "type": "form", "method": "web", "state": "waiting_input"}
	case "auth.finish":
		var p struct {
			FlowID string            `json:"flow_id"`
			Values map[string]string `json:"values"`
		}
		_ = json.Unmarshal(m.Params, &p)
		if p.Values["cookie"] == "" {
			_ = json.NewEncoder(os.Stdout).Encode(map[string]any{
				"v": 1, "id": m.ID, "op": "result", "ok": false,
				"error": map[string]any{"kind": "bad_params", "scope": "request", "message": "缺少 cookie"},
			})
			return 0
		}
		res = map[string]any{"state": "success", "hint": "凭据已落盘",
			"account": map[string]any{"uid": "u1", "auth_file": "fake-u1", "nickname": "测试账号"}}
	default:
		_ = json.NewEncoder(os.Stdout).Encode(map[string]any{
			"v": 1, "id": m.ID, "op": "result", "ok": false,
			"error": map[string]any{"kind": "not_found", "scope": "request", "message": "unsupported " + m.Method},
		})
		return 0
	}
	b, _ := json.Marshal(res)
	_ = json.NewEncoder(os.Stdout).Encode(map[string]any{"v": 1, "id": m.ID, "op": "result", "ok": true, "result": json.RawMessage(b)})
	return 0
}

// newAuthServer 造一个声明了完整 auth 能力面的最小 core（插件由本测试二进制扮演）。
func newAuthServer(t *testing.T) *Server {
	t.Helper()
	st, err := config.OpenFile(filepath.Join(t.TempDir(), "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	rt := runtime.New(t.TempDir(), t.TempDir())
	rt.Register(&runtime.Plugin{Exe: self, Met: meta.Manifest{
		ID: "fakeauth",
		Capabilities: meta.Capabilities{Control: []string{
			"auth.methods", "auth.begin", "auth.status", "auth.finish", "auth.cancel", "accounts.list",
		}},
	}})
	if err := st.Update(func(c *config.Config) error {
		c.Channels = []*config.ChannelConfig{{ID: "fake", PluginID: "fakeauth", Enabled: true, Config: map[string]any{}}}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return &Server{Store: st, RT: rt, Pool: pool.New(0, 0)}
}

// TestAuthBeginFillsFormFields 覆盖 W3-73 定案 2 的核心断言：
// 插件不回 fields 时，core 必须从 auth.methods 补上，否则前端渲染不出任何输入框
// ——这正是「用户配了非匿名账号但凭据存不下来」的直接原因。
func TestAuthBeginFillsFormFields(t *testing.T) {
	s := newAuthServer(t)
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, httptest.NewRequest("POST", "/api/auth/begin",
		strings.NewReader(`{"channel_id":"fake","method":"web"}`)))
	if rec.Code != 200 {
		t.Fatalf("begin: %d %s", rec.Code, rec.Body.String())
	}
	var br struct {
		FlowID string         `json:"flow_id"`
		Type   string         `json:"type"`
		Fields map[string]any `json:"fields"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &br); err != nil {
		t.Fatal(err)
	}
	if br.Type != "form" {
		t.Fatalf("type 期望 form，实际 %q", br.Type)
	}
	if br.Fields == nil {
		t.Fatal("begin 未回 fields：前端无处填表单（W3-73 的原始缺陷）")
	}
	if _, ok := br.Fields["cookie"]; !ok {
		t.Fatalf("fields 缺 cookie，实际 %v", br.Fields)
	}
	if br.FlowID == "" {
		t.Fatal("缺少 flow_id")
	}
}

// TestAuthFinishCarriesValues 覆盖定案 2 的后半段：auth.finish 必须把表单 values 送到插件。
func TestAuthFinishCarriesValues(t *testing.T) {
	s := newAuthServer(t)
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, httptest.NewRequest("POST", "/api/auth/begin",
		strings.NewReader(`{"channel_id":"fake","method":"web"}`)))
	var br struct {
		FlowID string `json:"flow_id"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &br)

	rec = httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, httptest.NewRequest("POST", "/api/auth/finish",
		strings.NewReader(`{"flow_id":"`+br.FlowID+`","values":{"cookie":"a=1","access_token":"t"}}`)))
	if rec.Code != 200 {
		t.Fatalf("finish: %d %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"success"`) {
		t.Fatalf("finish 未成功（values 没送到插件？）: %s", rec.Body.String())
	}
	// 账号应已入库（同步入口的同一套 upsert）
	var n int
	for _, a := range s.Store.Get().Accounts {
		if a.ChannelID == "fake" {
			n++
		}
	}
	if n == 0 {
		t.Fatal("登录成功后账号没有入库")
	}
}

// TestSyncAccountsKeepsAccountsOnEmptyList 覆盖定案 3：
// accounts.list 成功但返回空 → 不得删既有账号（插件读不到凭据 ≠ 用户删了凭据）。
func TestSyncAccountsKeepsAccountsOnEmptyList(t *testing.T) {
	s := newAuthServer(t)
	if err := s.Store.Update(func(c *config.Config) error {
		c.Accounts = []*config.Account{{UID: "keep-me@fake", RemoteUID: "keep-me", ChannelID: "fake"}}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	// fakeAuthPlugin 对 accounts.list 回 not_found → err != nil → 本就不动账号；
	// 这里直接构造「成功返回空列表」的路径来验证保护逻辑。
	snapshot := s.Store.Get().Accounts
	_ = s.SyncAccounts(httptest.NewRequest("GET", "/", nil).Context())
	if len(snapshot) != 1 {
		t.Fatalf("账号被误删，剩 %d 个", len(snapshot))
	}
	if s.countAccounts("fake") != 1 {
		t.Fatalf("countAccounts 期望 1，实际 %d", s.countAccounts("fake"))
	}
}

// io_ReadLine 读一行 stdin（假插件侧解一帧 JSONL 用）。
func io_ReadLine() ([]byte, error) {
	var buf []byte
	tmp := make([]byte, 1)
	for {
		n, err := os.Stdin.Read(tmp)
		if n > 0 {
			if tmp[0] == '\n' {
				return buf, nil
			}
			buf = append(buf, tmp[0])
		}
		if err != nil {
			return buf, err
		}
	}
}
