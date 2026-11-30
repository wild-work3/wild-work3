// 插件 serve 进程生命周期的端到端用例（W3-61 平台能力，W3-61 修订后官方样板不再带占位 UI）。
//
// 为什么用「测试二进制自扮演插件」：官方渠道/hook 样板已不再声明 UI slot（不占位、不空转），
// 而 webproc 这条链路（spawn → 读 serve-ready → /healthz 探活 → 反代目标 → 回收）仍是平台能力，
// 必须有覆盖。让测试把自己当插件跑，既不给生产树塞假页面，也不引入 python/node 依赖。
package webproc

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"wild-work3/main/protocol/cli"
	"wild-work3/main/protocol/meta"
)

// TestMain 在 `fakeserve` 角色下伪装成插件：写 serve-ready 帧 + 提供最小页面。
func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == "fakeserve" {
		fakePluginServe(os.Args[2:])
		return
	}
	os.Exit(m.Run())
}

// fakePluginServe 是插件侧的最小实现：与真插件一样复用 protocol/cli 的共享底座。
func fakePluginServe(args []string) {
	listen := "127.0.0.1:0"
	for i := 0; i < len(args); i++ {
		if args[i] == "--listen" && i+1 < len(args) {
			listen = args[i+1]
		}
	}
	ln, addr, err := cli.ListenLoopback(listen)
	if err != nil {
		fmt.Fprintln(os.Stderr, "fakeserve:", err)
		os.Exit(1)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, `{"ok":true}`) })
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, "<html><body>fake plugin ui "+r.URL.Path+"</body></html>")
	})
	if err := cli.ServeWeb(ln, addr, mux, nil, 0); err != nil {
		fmt.Fprintln(os.Stderr, "fakeserve:", err)
		os.Exit(1)
	}
}

// fakePlugin 返回一个指向「本测试二进制」的插件快照（Args 让 TestMain 进 fakeserve 角色）。
func fakePlugin(t *testing.T, id string) Plugin {
	t.Helper()
	return Plugin{
		ID: id, Version: "0.0.0",
		UI:  &meta.UI{Main: []meta.Slot{{ID: "home", Title: "测试页", Entry: "index.html"}}},
		Exe: mustSelf(t), Args: []string{"fakeserve"},
	}
}

func mustSelf(t *testing.T) string {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("定位测试二进制失败: %v", err)
	}
	return exe
}

// TestServeLifecycle 覆盖：未启动时 Target 为 nil → Ensure 拉起并读到 serve-ready →
// Target 可反代（真的取到页面）→ Stop 后端口撤销。
//
// 负对照（改坏 Manager.readReady 或去掉 /healthz 探活）会让本用例在 Ensure 处失败。
func TestServeLifecycle(t *testing.T) {
	m := New(t.TempDir(), nil)
	defer m.Shutdown()

	pl := fakePlugin(t, "fakeui")
	if !pl.HasUI() {
		t.Fatal("声明了 slot 应 HasUI")
	}
	m.Sync([]Plugin{pl})
	if m.Target("fakeui") != nil {
		t.Fatal("未 Ensure 前不该有反代目标")
	}
	if st := m.Status("fakeui"); st.State != StateStopped {
		t.Fatalf("初始状态应为 stopped，实得 %s", st.State)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	port, err := m.Ensure(ctx, "fakeui", 15*time.Second)
	if err != nil {
		t.Fatalf("Ensure 失败: %v", err)
	}
	if port <= 0 {
		t.Fatalf("端口非法: %d", port)
	}
	if st := m.Status("fakeui"); st.State != StateReady || st.Port != port {
		t.Fatalf("Ensure 后状态应 ready/端口一致，实得 %+v", st)
	}

	target := m.Target("fakeui")
	if target == nil {
		t.Fatal("ready 后 Target 应为非空")
	}
	// 反代目标真的能取到页面（证明 serve-ready 里的端口是活的，不是猜的）
	resp, err := http.Get(target.String() + "/index.html")
	if err != nil {
		t.Fatalf("取插件页面失败: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if !strings.Contains(string(body), "fake plugin ui") {
		t.Fatalf("页面内容不符: %s", body)
	}

	// 并发去重：再 Ensure 两次不应拉第二个进程（端口不变）
	p2, err := m.Ensure(ctx, "fakeui", 5*time.Second)
	if err != nil || p2 != port {
		t.Fatalf("重复 Ensure 应复用同一进程：port=%d err=%v", p2, err)
	}

	if err := m.Stop("fakeui"); err != nil {
		t.Fatalf("Stop 失败: %v", err)
	}
	if m.Target("fakeui") != nil {
		t.Fatal("Stop 后不该再有反代目标")
	}
	if st := m.Status("fakeui"); st.State != StateStopped {
		t.Fatalf("Stop 后应为 stopped，实得 %s", st.State)
	}
}

// TestSyncDropsUndeclaredUI 覆盖：插件卸载/去掉 UI 声明后快照里不再有它（占位 UI 不再进导航）。
func TestSyncDropsUndeclaredUI(t *testing.T) {
	m := New(t.TempDir(), nil)
	defer m.Shutdown()
	m.Sync([]Plugin{fakePlugin(t, "fakeui")})
	if len(m.Plugins()) != 1 {
		t.Fatalf("应有 1 个插件，实得 %d", len(m.Plugins()))
	}
	noUI := fakePlugin(t, "fakeui")
	noUI.UI = nil
	m.Sync([]Plugin{noUI})
	if got := len(m.Plugins()); got != 0 {
		t.Fatalf("去掉 UI 声明后不该再进导航（实际 %d 个）", got)
	}
	// 未声明的插件 Ensure 应明确报错，而不是静默起进程
	if _, err := m.Ensure(context.Background(), "fakeui", time.Second); err == nil {
		t.Fatal("未声明的插件 Ensure 应报错")
	}
}
