package api

import (
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"wild-work3/main/core/internal/config"
)

func TestProxySwitchPersistsIndependentlyOfURL(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	st, err := config.OpenFile(path)
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{Store: st}
	for _, body := range []string{
		`{"proxy":"socks5://127.0.0.1:1080","proxy_enabled":true}`,
		`{"proxy_enabled":false}`,
	} {
		rec := httptest.NewRecorder()
		s.Handler().ServeHTTP(rec, httptest.NewRequest("PUT", "/api/config", strings.NewReader(body)))
		if rec.Code != 200 {
			t.Fatalf("PUT: %d %s", rec.Code, rec.Body.String())
		}
	}
	reopened, err := config.OpenFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if reopened.Get().Proxy != "socks5://127.0.0.1:1080" || reopened.Get().ProxyEnabled {
		t.Fatalf("switch lost URL: %+v", reopened.Get())
	}
	rec := httptest.NewRecorder()
	(&Server{Store: reopened}).Handler().ServeHTTP(rec, httptest.NewRequest("GET", "/api/config", nil))
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"proxy_enabled":false`) || !strings.Contains(rec.Body.String(), `socks5://127.0.0.1:1080`) {
		t.Fatalf("GET: %d %s", rec.Code, rec.Body.String())
	}
}

// TestProxyEnvForPluginServe 锁住 W3-80：core 必须把生效代理以环境变量形式
// 下发给插件面板（serve 进程）——它拿不到 channel_config，只能靠 env。
//
// 现场表现：同一个 chatgpt 插件里对话正常（core 下发 channel_config），
// 但面板拉会话列表直连超时（serve 只拿到 --data/--listen）。这个用例防它复发。
func TestProxyEnvForPluginServe(t *testing.T) {
	st, err := config.OpenFile(filepath.Join(t.TempDir(), "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{Store: st}

	// 未配置 / 未启用 → 不下发（避免用空值覆盖插件自己的 HTTP_PROXY）
	if got := s.proxyEnv(); got != nil {
		t.Fatalf("未配置代理时应返回 nil，得到 %v", got)
	}

	if err := st.Update(func(c *config.Config) error {
		c.Proxy = "http://10.1.2.3:8080"
		c.ProxyEnabled = false
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if got := s.proxyEnv(); got != nil {
		t.Fatalf("代理未启用时不应下发，得到 %v", got)
	}

	if err := st.Update(func(c *config.Config) error { c.ProxyEnabled = true; return nil }); err != nil {
		t.Fatal(err)
	}
	env := s.proxyEnv()
	if env == nil {
		t.Fatal("启用代理后应下发环境变量")
	}
	// 四个大小写变体都要有：Go 认 HTTP_PROXY/HTTPS_PROXY，
	// 不少库（含部分 Python/Node 生态）只认小写。
	for _, k := range []string{"HTTPS_PROXY", "HTTP_PROXY", "https_proxy", "http_proxy"} {
		if env[k] != "http://10.1.2.3:8080" {
			t.Fatalf("%s = %q，期望 http://10.1.2.3:8080（全量 %v）", k, env[k], env)
		}
	}
}
