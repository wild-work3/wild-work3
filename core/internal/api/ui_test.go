package api

// ui_test.go 守住 UI 平台化的搬迁结果：core 的 Web UI 资产挂在 /ui/*（不再挂 /），
// 由 gateway 反代 /core/ui/* 到这里；错端口防呆随宿主框架迁到 gateway，core 不再做。
//
// 这条测试的价值在于「embed 静默为空」是编译器不会报的错——目录改名/漏提交时，
// 面板会变成一个永远 404 的空白页，而管理 API 全部正常，很难一眼看出。

import (
	"net/http/httptest"
	"strings"
	"testing"
)

func TestUIEmbeddedAndServe(t *testing.T) {
	h := uiHandler()
	for _, tc := range []struct{ path, wantContains string }{
		{"/index.html", "wild-work3"},
		{"/app.js", "async function"},
		{"/style.css", ":"},
	} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest("GET", tc.path, nil))
		if rec.Code != 200 {
			t.Fatalf("%s = %d，应为 200（embed 是否漏了 web 目录？）", tc.path, rec.Code)
		}
		if body := rec.Body.String(); !strings.Contains(body, tc.wantContains) {
			t.Fatalf("%s 内容不含 %q（前 80 字节：%q）", tc.path, tc.wantContains, body[:min(80, len(body))])
		}
	}
}

// TestUIRoutesDontShadowAPI 确认 /ui/* 没把 /api/* 吃掉（两者挂在不同前缀，互不干扰）。
func TestUIRoutesDontShadowAPI(t *testing.T) {
	s := &Server{Ver: map[string]string{"core": "test"}}
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, httptest.NewRequest("GET", "/api/health", nil))
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"ok"`) {
		t.Fatalf("/api/health = %d %s，应命中 health 而不是 UI", rec.Code, rec.Body.String())
	}
	// /ui/ 前缀能取到页面
	rec = httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, httptest.NewRequest("GET", "/ui/index.html", nil))
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "wild-work3") {
		t.Fatalf("/ui/index.html = %d，应命中 core 页面资源", rec.Code)
	}
}

// TestCoreUISlotsShape 守住 core 上报的 UI slot 形状（gateway 宿主据此渲染导航）。
func TestCoreUISlotsShape(t *testing.T) {
	s := &Server{Ver: map[string]string{"core": "test"}}
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, httptest.NewRequest("GET", "/api/ui/slots", nil))
	if rec.Code != 200 {
		t.Fatalf("/api/ui/slots = %d", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, `"accounts"`) || !strings.Contains(body, `"models"`) {
		t.Fatalf("core slots 缺主面板标签：%s", body)
	}
	if !strings.Contains(body, `"settings"`) {
		t.Fatalf("core slots 缺设置标签：%s", body)
	}
}
