package api

import (
	"path/filepath"
	"testing"

	"wild-work3/main/core/internal/config"
)

// TestChCfgInjectsCoreProxy 覆盖 W3-73 定案 1 的 core 侧：所有下发给插件的配置
// 都必须经过 EffectiveConfig，把用户启用中的代理送到插件。
//
// 这是本次真实故障的根因：core 段的 proxy 是死字段，插件拿到的 channel_config /
// params.config 里从来没有 proxy，于是国内不可直连的渠道（chatgpt.com）直接超时。
func TestChCfgInjectsCoreProxy(t *testing.T) {
	st, err := config.OpenFile(filepath.Join(t.TempDir(), "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Update(func(c *config.Config) error {
		c.Proxy, c.ProxyEnabled = "http://10.126.126.1:10809", true
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	s := &Server{Store: st}
	ch := &config.ChannelConfig{ID: "chatgpt", PluginID: "chatgpt", Config: map[string]any{}}
	if got, _ := s.chCfg(ch)["proxy"].(string); got != "http://10.126.126.1:10809" {
		t.Fatalf("chCfg 未注入代理，实际 %v", s.chCfg(ch))
	}
	// 关掉开关后必须不再注入（用户改开关应立即生效，不需要重启 core）
	if err := st.Update(func(c *config.Config) error { c.ProxyEnabled = false; return nil }); err != nil {
		t.Fatal(err)
	}
	if _, ok := s.chCfg(ch)["proxy"]; ok {
		t.Fatal("proxy_enabled=false 时仍注入代理")
	}
	// 渠道级配置优先于 core 级
	ch2 := &config.ChannelConfig{ID: "x", Config: map[string]any{"proxy": "socks5h://127.0.0.1:1080"}}
	if err := st.Update(func(c *config.Config) error { c.ProxyEnabled = true; return nil }); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.chCfg(ch2)["proxy"].(string); got != "socks5h://127.0.0.1:1080" {
		t.Fatalf("渠道级代理应优先，实际 %s", got)
	}
}
