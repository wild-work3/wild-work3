package main

import (
	"testing"

	"wild-work3/main/gateway/internal/webproc"
	"wild-work3/main/protocol/meta"
)

// TestRouteTargetMatch 只验 prefix 匹配与 auth 解析（不触发插件启动）。
func TestRouteTargetMatch(t *testing.T) {
	m := webproc.New(t.TempDir(), nil)
	defer m.Shutdown()
	u := &uiRT{wpm: m, coreBase: func() string { return "" }}
	m.Sync([]webproc.Plugin{{
		ID: "agent", Version: "1",
		HTTPRoutes: []meta.HTTPRoute{{Prefix: "/tools", Auth: "none"}, {Prefix: "/tool_downloads", Auth: "none"}},
	}})
	id, auth := u.matchRoute("/tools/foo/bar")
	if id != "agent" || auth != "none" {
		t.Fatalf("应匹配 /tools: id=%q auth=%q", id, auth)
	}
	if id, _ := u.matchRoute("/toolsx"); id != "" {
		t.Fatalf("/toolsx 不应匹配 /tools: %q", id)
	}
	if id, _ := u.matchRoute("/other"); id != "" {
		t.Fatalf("不相关路径不应匹配: %q", id)
	}
}
