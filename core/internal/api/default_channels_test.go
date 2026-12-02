package api

import (
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"wild-work3/main/core/internal/config"
	"wild-work3/main/core/internal/pool"
	"wild-work3/main/core/internal/runtime"
	"wild-work3/main/protocol/meta"
)

func TestChannelPostVirtualAccountOnlyWithoutAuthBegin(t *testing.T) {
	st, err := config.OpenFile(filepath.Join(t.TempDir(), "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	rt := runtime.New(t.TempDir(), t.TempDir())
	rt.Register(&runtime.Plugin{Met: meta.Manifest{ID: "oauth", MultiChannels: true, Capabilities: meta.Capabilities{Control: []string{"auth.begin"}}}})
	rt.Register(&runtime.Plugin{Met: meta.Manifest{ID: "key", MultiChannels: true}})
	s := &Server{Store: st, RT: rt, Pool: pool.New(time.Second, time.Second)}
	for _, id := range []string{"oauth", "key"} {
		rec := httptest.NewRecorder()
		s.Handler().ServeHTTP(rec, httptest.NewRequest("POST", "/api/channels", strings.NewReader(`{"channel_id":"`+id+`","plugin_id":"`+id+`"}`)))
		if rec.Code != 200 {
			t.Fatalf("POST %s: %d %s", id, rec.Code, rec.Body.String())
		}
	}
	got := st.Get()
	if len(got.Accounts) != 1 || got.Accounts[0].ChannelID != "key" || len(s.Pool.List()) != 1 {
		t.Fatalf("unexpected virtual accounts: %+v", got.Accounts)
	}
}

func TestDeleteChannelRemovesAllAccounts(t *testing.T) {
	st, err := config.OpenFile(filepath.Join(t.TempDir(), "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Update(func(c *config.Config) error {
		c.Channels = append(c.Channels, &config.ChannelConfig{ID: "ch", PluginID: "plugin", Enabled: true})
		for _, uid := range []string{"alice", "bob", "carol"} {
			c.Accounts = append(c.Accounts, &config.Account{UID: uid, ChannelID: "ch"})
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	rt := runtime.New(t.TempDir(), t.TempDir())
	rt.Register(&runtime.Plugin{Met: meta.Manifest{ID: "plugin", }})
	p := pool.New(time.Second, time.Second)
	for _, uid := range []string{"alice", "bob", "carol"} {
		p.Upsert(pool.Entry{UID: uid, ChannelID: "ch"})
	}
	s := &Server{Store: st, RT: rt, Pool: p}
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, httptest.NewRequest("DELETE", "/api/channels/ch", nil))
	if rec.Code != 200 || len(st.Get().Accounts) != 0 || len(st.Get().Channels) != 0 || len(p.List()) != 0 {
		t.Fatalf("DELETE: status=%d channels=%+v accounts=%+v pool=%+v", rec.Code, st.Get().Channels, st.Get().Accounts, p.List())
	}
}

func TestUninstalledPluginHiddenFromChannelAndAccountViews(t *testing.T) {
	st, err := config.OpenFile(filepath.Join(t.TempDir(), "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Update(func(c *config.Config) error {
		for _, id := range []string{"installed", "removed"} {
			c.Channels = append(c.Channels, &config.ChannelConfig{ID: id, PluginID: id, Enabled: true})
			c.Accounts = append(c.Accounts, &config.Account{UID: id, ChannelID: id})
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	rt := runtime.New(t.TempDir(), t.TempDir())
	rt.Register(&runtime.Plugin{Met: meta.Manifest{ID: "installed", }})
	s := &Server{Store: st, RT: rt, Pool: pool.New(time.Second, time.Second)}
	for _, path := range []string{"/api/channels", "/api/accounts", "/api/state"} {
		rec := httptest.NewRecorder()
		s.Handler().ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
		if rec.Code != 200 || strings.Contains(rec.Body.String(), `"removed"`) || !strings.Contains(rec.Body.String(), `"installed"`) {
			t.Fatalf("GET %s: %d %s", path, rec.Code, rec.Body.String())
		}
	}
	got := st.Get()
	if len(got.Channels) != 2 || len(got.Accounts) != 2 {
		t.Fatalf("uninstall erased data: %+v", got)
	}
	rt.Register(&runtime.Plugin{Met: meta.Manifest{ID: "removed", }})
	if len(s.channelsView()) != 2 || len(s.accountsView("")) != 2 {
		t.Fatal("reinstall did not restore views")
	}
}

// TestChannelsViewFreeFlag 锁住 W3-78：渠道视图把插件声明的「开箱即用免费通道」标成 free，
// 前端据此不出「＋ 添加」按钮。两条路径都要认出：按当前 ID、按预置印记 DefaultID（改名后）。
func TestChannelsViewFreeFlag(t *testing.T) {
	st, err := config.OpenFile(filepath.Join(t.TempDir(), "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Update(func(c *config.Config) error {
		c.Channels = append(c.Channels,
			&config.ChannelConfig{ID: "chatgpt", PluginID: "chatgpt", Enabled: true},
			&config.ChannelConfig{ID: "chatgpt-anon", PluginID: "chatgpt", Enabled: true, DefaultID: "chatgpt-anon"},
			// 用户把内建匿名渠道改名成 myanon：ID 不再是 chatgpt-anon，但印记还在，仍应标 free
			// （否则改名后会凭空冒出一个「＋ 添加」按钮，暗示用户可以再加一个匿名通道）。
			&config.ChannelConfig{ID: "myanon", PluginID: "chatgpt", Enabled: true, DefaultID: "chatgpt-anon"},
		)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	rt := runtime.New(t.TempDir(), t.TempDir())
	rt.Register(&runtime.Plugin{Met: meta.Manifest{ID: "chatgpt", DefaultChannels: []meta.DefaultChannel{
		{ID: "chatgpt", Name: "ChatGPT"},
		{ID: "chatgpt-anon", Name: "ChatGPT 匿名", Free: true},
	}}})
	s := &Server{Store: st, RT: rt, Pool: pool.New(time.Second, time.Second)}
	got := map[string]bool{}
	for _, v := range s.channelsView() {
		got[v.ChannelID] = v.Free
	}
	if got["chatgpt"] {
		t.Fatal("登录渠道不该标 free（它需要用户粘贴凭据）")
	}
	if !got["chatgpt-anon"] {
		t.Fatal("chatgpt-anon 应标 free（ID 命中）")
	}
	if !got["myanon"] {
		t.Fatal("改名后的 myanon 应仍标 free（靠 DefaultID 印记认出）")
	}
}
