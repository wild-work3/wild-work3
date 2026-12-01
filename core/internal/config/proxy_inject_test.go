package config

import "testing"

// TestEffectiveConfigInjectsProxy 覆盖 W3-73 定案 1：core.proxy 必须真正下发到插件。
//
// 背景：core 段的 proxy 自 W3-35 起是死字段（零消费点），用户配了等于没配——
// chatgpt/gpt-6 因此直连上游超时（实测 dial tcp ... failed，而 -x 代理 2.5s 通）。
func TestEffectiveConfigInjectsProxy(t *testing.T) {
	const px = "http://10.126.126.1:10809"
	cases := []struct {
		name    string
		cfg     map[string]any
		proxy   string
		enabled bool
		want    string // 期望下发的 proxy 值（"" = 不该有 proxy 键）
	}{
		{"启用+有值→注入", map[string]any{"region": "cn"}, px, true, px},
		{"未启用→不注入", map[string]any{"region": "cn"}, px, false, ""},
		{"启用但空值→不注入", map[string]any{"region": "cn"}, "", true, ""},
		{"渠道已显式配置→渠道优先", map[string]any{"proxy": "socks5h://127.0.0.1:1080"}, px, true, "socks5h://127.0.0.1:1080"},
		{"渠道配置空串视为未设置→注入", map[string]any{"proxy": ""}, px, true, px},
		{"nil 配置也能注入", nil, px, true, px},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ch := &ChannelConfig{Config: c.cfg}
			got := ch.EffectiveConfig(c.proxy, c.enabled)
			v, ok := got["proxy"]
			if c.want == "" {
				if ok {
					t.Fatalf("不该有 proxy 键，实际 %v", v)
				}
				return
			}
			if s, _ := v.(string); s != c.want {
				t.Fatalf("proxy 期望 %q 实际 %v", c.want, v)
			}
		})
	}
}

// TestEffectiveConfigDoesNotMutateSource 注入是拷贝，不能改到渠道原始配置
// （否则一旦注入，用户后来关掉代理也不会生效——渠道里已经"显式配置"了）。
func TestEffectiveConfigDoesNotMutateSource(t *testing.T) {
	src := map[string]any{"region": "cn"}
	ch := &ChannelConfig{Config: src}
	_ = ch.EffectiveConfig("http://p:1", true)
	if _, ok := src["proxy"]; ok {
		t.Fatal("EffectiveConfig 污染了渠道原始配置")
	}
	// 不注入时必须原样返回（避免无谓拷贝）
	if got := ch.EffectiveConfig("", false); len(got) != 1 || got["region"] != "cn" {
		t.Fatalf("未注入时应原样返回，实际 %v", got)
	}
}
