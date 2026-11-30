// /ext/<id>/* 反代行为回归（W3-61 UI 平台化）。
//
// 官方样板插件已不再声明占位 UI（W3-61 修订），所以这条链路只能在这里用假上游锁住：
// 剥前缀、无尾斜杠 308、未声明 UI 明确 404、注入来源头。
package proxy

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

// newExtProxy 起一个假插件 serve（只回显收到的路径），返回反代 handler 与基址。
func newExtProxy(t *testing.T) (http.Handler, *url.URL) {
	t.Helper()
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = w.Write([]byte("path=" + r.URL.Path + "|upstream=" + r.Header.Get("X-WW3-Upstream")))
	}))
	t.Cleanup(up.Close)
	u, err := url.Parse(up.URL)
	if err != nil {
		t.Fatal(err)
	}
	p := &Proxy{ExtURL: func(id string) *url.URL {
		if id == "declared" { // 只有声明了 UI 的插件才给目标
			return u
		}
		return nil
	}}
	return p.Handler(), u
}

func doGet(t *testing.T, h http.Handler, path string) (int, string, http.Header, string) {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
	return rec.Code, rec.Header().Get("Location"), rec.Header(), rec.Body.String()
}

func TestExtStripsPrefix(t *testing.T) {
	h, _ := newExtProxy(t)
	code, _, hdr, body := doGet(t, h, "/ext/declared/index.html")
	if code != http.StatusOK {
		t.Fatalf("已声明插件的页面应 200，实得 %d %s", code, body)
	}
	// 插件 HTTP 根下看到的是 /index.html —— 前缀必须剥干净，否则插件页面里的相对路径全 404
	if !strings.Contains(body, "path=/index.html") {
		t.Fatalf("上游收到路径未剥前缀: %s", body)
	}
	if !strings.Contains(body, "upstream=ext:declared") {
		t.Fatalf("未注入来源头: %s", body)
	}
	_ = hdr
}

func TestExtRedirectsMissingSlash(t *testing.T) {
	h, _ := newExtProxy(t)
	code, loc, _, _ := doGet(t, h, "/ext/declared")
	// 308 而非 301/302：方法与非幂等语义必须保留；相对资源解析依赖尾斜杠
	if code != http.StatusPermanentRedirect || loc != "/ext/declared/" {
		t.Fatalf("无尾斜杠应 308 到 /ext/declared/，实得 %d %q", code, loc)
	}
}

func TestExtUndeclaredPlugin404(t *testing.T) {
	h, _ := newExtProxy(t)
	code, _, _, body := doGet(t, h, "/ext/nosuch/index.html")
	if code != http.StatusNotFound {
		t.Fatalf("未声明 UI 的插件应 404，实得 %d", code)
	}
	if !strings.Contains(body, "nosuch") {
		t.Fatalf("404 文案要能看出是哪个插件: %s", body)
	}
}

func TestExtRejectsIllegalID(t *testing.T) {
	h, _ := newExtProxy(t)
	for _, p := range []string{"/ext//index.html", "/ext/a%5Cb/x"} {
		code, _, _, _ := doGet(t, h, p)
		if code == http.StatusOK {
			t.Fatalf("非法插件 ID 路径不该被当正常反代: %s → %d", p, code)
		}
	}
}
