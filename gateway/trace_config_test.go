package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"wild-work3/main/protocol/cli"
)

func TestGatewayTraceConfigPersistsWithoutRuntimeToggle(t *testing.T) {
	cli.SetTrace(false)
	defer cli.SetTrace(false)
	dir := t.TempDir()
	cfg := newGWConfig(dir)
	put := func(body string) {
		t.Helper()
		w := httptest.NewRecorder()
		gwConfigHandler(cfg, nil)(w, httptest.NewRequest(http.MethodPut, "/gw/config", strings.NewReader(body)))
		if w.Code != http.StatusOK {
			t.Fatalf("PUT: %d %s", w.Code, w.Body.String())
		}
		if !strings.Contains(w.Body.String(), "重启 gateway 后生效") {
			t.Fatalf("misleading response: %s", w.Body.String())
		}
	}
	put(`{"trace":true}`)
	if cli.TraceEnabled() {
		t.Fatal("PUT must not claim or enable runtime trace")
	}
	if !newGWConfig(dir).Get().Trace {
		t.Fatal("trace not persisted")
	}
	w := httptest.NewRecorder()
	gwConfigHandler(cfg, nil)(w, httptest.NewRequest(http.MethodGet, "/gw/config", nil))
	var state map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &state); err != nil || state["trace"] != true {
		t.Fatalf("GET: %s %v", w.Body.String(), err)
	}
	put(`{"trace":false}`)
	if newGWConfig(dir).Get().Trace {
		t.Fatal("disable not persisted")
	}
}
