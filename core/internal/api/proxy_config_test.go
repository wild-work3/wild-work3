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
