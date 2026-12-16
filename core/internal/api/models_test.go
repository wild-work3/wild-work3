package api

import (
	"context"
	"encoding/json"
	"os"
	"testing"
	"time"

	"wild-work3/main/core/internal/config"
	"wild-work3/main/core/internal/runtime"
	"wild-work3/main/protocol/meta"
)

// TestModelInfosReadPathNeverFetches 读路径**不得**现场拉取 models.list（W3-93）。
//
// 这是本次缺陷的根因防线：早先 `modelInfosOfChannel` 在缓存未命中时会同步
// `models.list`（spawn 插件进程）。gateway `/v1/models` 并发查 18 个渠道时，
// 冷缓存把插件进程全部拉起，累计超时就成批丢渠道（现场 245 → 36 条）。
//
// 判据：给一个 RT == nil 的 Server（任何拉取都会 panic 或返回空），
// 且内存/落盘缓存都没有数据 → 必须**立刻**返回「仅 ID」，不阻塞、不拉取。
func TestModelInfosReadPathNeverFetches(t *testing.T) {
	modelInfoCache.Lock()
	modelInfoCache.m = map[string]modelInfoEntry{}
	modelInfoCache.Unlock()

	// 真实 Manager + 空插件目录：任何 IPC 都会失败并留下痕迹（耗时/缓存条目）。
	// 用 RT=nil 抓不住旧行为（fetchModelInfos 在 RT==nil 时直接 return nil，
	// 与只读路径结果相同）——负对照已验证过这一点。
	mgr := runtime.New(t.TempDir(), t.TempDir())
	s := &Server{DataDir: t.TempDir(), RT: mgr}
	ch := &config.ChannelConfig{
		ID: "ch1", PluginID: "plug-nonexistent", Enabled: true,
		Models: []string{"m1", "m2", "m3"},
	}

	start := time.Now()
	got := s.modelInfosOfChannel(context.Background(), ch)
	elapsed := time.Since(start)

	if len(got) != 3 {
		t.Fatalf("条目数 = %d, want 3（仅 ID 兜底）: %#v", len(got), got)
	}
	for i, id := range ch.Models {
		if got[i].ID != id {
			t.Fatalf("第 %d 条 ID = %q, want %q", i, got[i].ID, id)
		}
		// 未命中缓存 ⇒ 档位必须为空（未声明），不许臆造。
		if len(got[i].Efforts) != 0 || got[i].DefaultEffort != "" {
			t.Fatalf("缓存未命中却带了档位: %#v", got[i])
		}
	}
	// 只读路径必须是**同步立即返回**：一旦现拉就要走 Manager.Call（建进程/超时），
	// 这里给 300ms 上限——只读路径实测 <1ms，现拉对不存在的插件也要走完整 spawn 流程。
	if elapsed > 300*time.Millisecond {
		t.Fatalf("读路径耗时 %v（>300ms）——它一定在尝试现场拉取（W3-93 禁止）", elapsed)
	}
	// 二次调用必须走同一路径（缓存仍未命中，但依旧不拉取）
	if again := s.modelInfosOfChannel(context.Background(), ch); len(again) != 3 {
		t.Fatalf("第二次调用条目数 = %d", len(again))
	}
}

// TestModelInfosUsesCacheWhenPresent 有缓存时必须原样使用（不因「只读」而丢能力）。
func TestModelInfosUsesCacheWhenPresent(t *testing.T) {
	// 清掉全局内存缓存，避免其它用例污染
	modelInfoCache.Lock()
	modelInfoCache.m = map[string]modelInfoEntry{}
	modelInfoCache.Unlock()

	s := &Server{DataDir: t.TempDir()}
	ch := &config.ChannelConfig{ID: "ch2", PluginID: "plug2", Enabled: true, Models: []string{"a", "b"}}
	cacheModelInfos("plug2", []meta.ModelInfo{
		{ID: "a", Name: "A", Efforts: []string{"low", "high"}, DefaultEffort: "high"},
		{ID: "b", Name: "B"},
	})
	got := s.modelInfosOfChannel(context.Background(), ch)
	if len(got) != 2 {
		t.Fatalf("条目数 = %d, want 2", len(got))
	}
	if got[0].ID != "a" || len(got[0].Efforts) != 2 || got[0].DefaultEffort != "high" {
		t.Fatalf("缓存里的档位没被用上: %#v", got[0])
	}
}

// TestModelInfosOrderFollowsChannel 输出顺序必须跟随渠道 Models 的 ID 顺序，
// 不跟随缓存里的顺序（多出丢弃、缺的补 ID-only）。
func TestModelInfosOrderFollowsChannel(t *testing.T) {
	modelInfoCache.Lock()
	modelInfoCache.m = map[string]modelInfoEntry{}
	modelInfoCache.Unlock()

	s := &Server{DataDir: t.TempDir()}
	ch := &config.ChannelConfig{ID: "ch3", PluginID: "plug3", Enabled: true, Models: []string{"x", "y", "z"}}
	// 缓存里给倒序 + 一个多余的
	cacheModelInfos("plug3", []meta.ModelInfo{
		{ID: "z", Name: "Z"}, {ID: "y", Name: "Y"}, {ID: "extra", Name: "E"},
	})
	got := s.modelInfosOfChannel(context.Background(), ch)
	want := []string{"x", "y", "z"}
	if len(got) != len(want) {
		t.Fatalf("条目数 = %d, want %d", len(got), len(want))
	}
	for i, id := range want {
		if got[i].ID != id {
			t.Fatalf("第 %d 条 = %q, want %q（必须跟随渠道顺序）", i, got[i].ID, id)
		}
	}
}

// TestModelsFresh 缓存新鲜度判定：全部 ID 命中才算新鲜。
func TestModelsFresh(t *testing.T) {
	modelInfoCache.Lock()
	modelInfoCache.m = map[string]modelInfoEntry{}
	modelInfoCache.Unlock() // 先放锁再断言：持锁调 t.Fatal 会让后续用例永久等待

	if fresh := (&Server{}).modelsFresh(&config.ChannelConfig{
		PluginID: "p", Models: []string{"a"},
	}); fresh {
		t.Fatal("空缓存不应判为新鲜")
	}
	cacheModelInfos("p", []meta.ModelInfo{{ID: "a"}})
	if !(&Server{}).modelsFresh(&config.ChannelConfig{PluginID: "p", Models: []string{"a"}}) {
		t.Fatal("全部命中应判为新鲜")
	}
	if (&Server{}).modelsFresh(&config.ChannelConfig{PluginID: "p", Models: []string{"a", "b"}}) {
		t.Fatal("有一个未命中就必须判为不新鲜")
	}
	// 无模型列表（Models 为空）**不是**「新鲜」：那是「还没拉过」。
	// 之前这里断言「视为新鲜」，于是合上 prefetch 的 len(Models)>0 过滤，
	// 空列表渠道永远不会被预取（dist 的 workbuddyai/qodercom 实测就是 0 模型）。
	// 现在判据是：空 Models 时只有落盘缓存里有且仍新鲜才不拉。
	if (&Server{}).modelsFresh(&config.ChannelConfig{PluginID: "p"}) {
		t.Fatal("无模型列表且无缓存：必须判为不新鲜，否则永远不预取")
	}
	// 盘上有缓存（且未过期，且桶里有**本实例前缀**的模型）→ 才算新鲜，不重复拉。
	// （桶是插件级的：同一插件多实例共享一个桶，qoder 三区靠前缀区分）
	dir := t.TempDir()
	persistModelCache(dir, "p", []meta.ModelInfo{{ID: "p/a"}})
	s := &Server{DataDir: dir}
	if !s.modelsFresh(&config.ChannelConfig{ID: "p", PluginID: "p"}) {
		t.Fatal("空 Models 但盘上有该实例前缀的新鲜缓存，应判为新鲜（不重复预取）")
	}
	// 桶里只有**别的实例**前缀（qoder 的 qodercn 拉过、qodercom 没拉）→ 不算新鲜，必须拉
	if s.modelsFresh(&config.ChannelConfig{ID: "other", PluginID: "p"}) {
		t.Fatal("只有别的实例前缀的缓存不能算本实例已拉过（qodercom 被共享桶误判的教训）")
	}
	// 缓存偏旧（超过 TTL）→ 重新拉
	h := &Server{DataDir: t.TempDir()}
	persistModelCache(h.DataDir, "p", []meta.ModelInfo{{ID: "p/a"}})
	b, _ := os.ReadFile(modelCachePath(h.DataDir))
	var doc map[string]any
	_ = json.Unmarshal(b, &doc)
	if pl, ok := doc["plugins"].(map[string]any); ok {
		if pp, ok := pl["p"].(map[string]any); ok {
			pp["fetched"] = time.Now().Add(-2 * time.Hour).Format(time.RFC3339)
		}
	}
	if nb, err := json.Marshal(doc); err == nil {
		_ = os.WriteFile(modelCachePath(h.DataDir), nb, 0o600)
	}
	if h.modelsFresh(&config.ChannelConfig{ID: "p", PluginID: "p"}) {
		t.Fatal("缓存超过 TTL 应判为不新鲜")
	}
}
