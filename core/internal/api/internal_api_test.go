package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"wild-work3/main/core/internal/config"
	"wild-work3/main/core/internal/runtime"
	"wild-work3/main/protocol/meta"
)

func newInternalServer(t *testing.T) *Server {
	t.Helper()
	st, err := config.OpenFile(filepath.Join(t.TempDir(), "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	rt := runtime.New(t.TempDir(), t.TempDir())
	rt.Register(&runtime.Plugin{Met: meta.Manifest{ID: "demo", Capabilities: meta.Capabilities{Control: []string{"echo.plain"}}}})
	return &Server{Store: st, RT: rt}
}

func TestInternalPluginsListsManifests(t *testing.T) {
	s := newInternalServer(t)
	req := httptest.NewRequest(http.MethodGet, "/internal/plugins", nil)
	rec := httptest.NewRecorder()
	if err := s.internalPlugins(rec, req); err != nil {
		t.Fatal(err)
	}
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"demo"`) {
		t.Fatalf("应列出插件 manifest: %d %s", rec.Code, rec.Body.String())
	}
}

func TestInternalInvokeValidation(t *testing.T) {
	s := newInternalServer(t)
	// 插件未装
	if _, err := s.InvokePlugin(context.Background(), "nope", "m", nil, "", false); err == nil || !strings.Contains(err.Error(), "未安装") {
		t.Fatalf("未装插件应报错: %v", err)
	}
	// 未声明能力
	if _, err := s.InvokePlugin(context.Background(), "demo", "no.such", nil, "", false); err == nil || !strings.Contains(err.Error(), "未声明能力") {
		t.Fatalf("未声明能力应 not_supported: %v", err)
	}
	// HTTP 入口缺参数
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/internal/invoke", strings.NewReader(`{}`))
	if err := s.internalInvoke(rec, req); err == nil || !strings.Contains(err.Error(), "必填") {
		t.Fatalf("缺参数应报错: %v", err)
	}
	_ = json.Valid
}

// TestInternalToolExecValidationAndSpawn（W3-96）：core 只做插件/工具存在性校验与通用 CLI spawn。
func TestInternalToolExecValidation(t *testing.T) {
	s := newInternalServer(t)
	// 插件未装
	if _, err := s.ExecTool(context.Background(), "nope", "x", nil, "", false, 0); err == nil || !strings.Contains(err.Error(), "未安装") {
		t.Fatalf("未装插件应报错: %v", err)
	}
	// 未声明工具
	if _, err := s.ExecTool(context.Background(), "demo", "no-such-tool", nil, "", false, 0); err == nil || !strings.Contains(err.Error(), "未声明工具") {
		t.Fatalf("未声明工具应报错: %v", err)
	}
	// HTTP 入口缺参数
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/internal/tool-exec", strings.NewReader(`{}`))
	if err := s.internalToolExec(rec, req); err == nil || !strings.Contains(err.Error(), "必填") {
		t.Fatalf("缺参数应报错: %v", err)
	}
}
