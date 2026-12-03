package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"wild-work3/main/gateway/internal/webproc"
)

func TestUILayoutFirstSnapshotReady(t *testing.T) {
	coreReady := false
	core := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/ui/slots":
			if !coreReady {
				http.Error(w, "not ready", http.StatusServiceUnavailable)
				return
			}
			w.Write([]byte(`{"main":[{"id":"home","title":"首页","entry":"ui/home.html"}]}`))
		case "/api/plugins/web":
			w.Write([]byte(`[]`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer core.Close()
	m := webproc.New(t.TempDir(), nil)
	defer m.Shutdown()
	u := &uiRT{wpm: m, coreBase: func() string { return core.URL }}
	layout := func() struct {
		Ready bool `json:"ready"`
		Main  []struct {
			Owner string `json:"owner"`
		} `json:"main"`
	} { t.Helper(); w := httptest.NewRecorder(); u.uiLayoutHandler()(w, httptest.NewRequest(http.MethodGet, "/gw/ui/layout", nil)); if w.Code != http.StatusOK {
		t.Fatalf("layout status: %d", w.Code)
	}; var v struct {
		Ready bool `json:"ready"`
		Main  []struct {
			Owner string `json:"owner"`
		} `json:"main"`
	}; if err := json.Unmarshal(w.Body.Bytes(), &v); err != nil {
		t.Fatal(err)
	}; return v }
	if layout().Ready {
		t.Fatal("core 和插件快照均未就绪")
	}
	coreReady = true
	if layout().Ready {
		t.Fatal("只有 core 就绪，插件快照仍未加载")
	}
	if err := u.refreshPluginWeb(); err != nil {
		t.Fatal(err)
	}
	if v := layout(); !v.Ready || len(v.Main) != 2 || v.Main[0].Owner != "core" {
		t.Fatalf("unexpected layout: %+v", v)
	}
	coreReady = false
	if layout().Ready {
		t.Fatal("core slots 不可用时不能报告 ready")
	}
}
