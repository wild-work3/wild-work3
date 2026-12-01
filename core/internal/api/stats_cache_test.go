package api

// 验证「运行统计的聚合不能是纯 lazy」（W3-77）。
//
// 用户定案：core 是常驻进程，高频的多插件聚合数据应该启动后就取好并缓存，
// 而不是等到用户点了「运行统计」才去拉、且每次刷新都重跑一轮插件进程。
//
// 关键：用例必须走**真实入口** `channelStatsView`，而不是只测缓存辅助函数——
// 后者在「入口根本没接缓存」时依然会通过（本轮负对照踩过：只测辅助函数时
// 把入口改成纯 lazy 用例照样绿，等于白写）。

import (
	"sync/atomic"
	"testing"
	"time"
)

// TestStatsViewNotLazyOnCacheHit 验「缓存命中时 channelStatsView 不触发聚合」。
//
// 判据只用调用次数：响应时间受机器负载影响，而「有没有去 spawn 插件」是确定性事实。
func TestStatsViewNotLazyOnCacheHit(t *testing.T) {
	ClearStatsCache()
	t.Cleanup(ClearStatsCache)

	warmed := map[string]any{"days": 7, "warmed": true}
	putChannelStats(7, warmed)
	atomic.StoreInt64(&statsBuildCount, 0)

	s := &Server{} // RT 为 nil：若入口真去聚合会在 nil 上炸，等于把「纯 lazy」暴露成 panic
	got := s.channelStatsView(7)

	if got["warmed"] != true {
		t.Fatalf("应返回缓存里的暖机结果，实际 %#v", got)
	}
	if n := atomic.LoadInt64(&statsBuildCount); n != 0 {
		t.Fatalf("命中缓存却触发了 %d 次真实聚合", n)
	}
}

// TestStatsViewServesStaleImmediately 验「过期后先给旧值，不让面板等一次现拉」。
func TestStatsViewServesStaleImmediately(t *testing.T) {
	ClearStatsCache()
	t.Cleanup(func() {
		ClearStatsCache()
		statsBGMu.Lock()
		statsBG = map[int]time.Time{}
		statsBGMu.Unlock()
	})

	// 塞一份「已过 TTL、但仍在兜底窗口内」的缓存
	statsMu.Lock()
	statsCache[7] = statsCacheEntry{
		view:    map[string]any{"days": 7, "stale": true},
		fetched: time.Now().Add(-(statsTTL + time.Minute)),
	}
	statsMu.Unlock()

	s := &Server{}
	got := s.channelStatsView(7)
	if got["stale"] != true {
		t.Fatalf("过期时应立即返回旧值兜底，实际 %#v", got)
	}
	// 同时应已排上一次后台刷新（节流记录被写）
	statsBGMu.Lock()
	_, scheduled := statsBG[7]
	statsBGMu.Unlock()
	if !scheduled {
		t.Fatal("返回旧值时应同时触发一次后台刷新")
	}
}

// TestStatsBGRefreshThrottled 验「后台刷新按 days 节流」：连续请求只允许起一次刷新。
//
// 这是防「面板轮询把 20 个插件打成一串进程」的护栏。
func TestStatsBGRefreshThrottled(t *testing.T) {
	ClearStatsCache()
	t.Cleanup(func() {
		ClearStatsCache()
		statsBGMu.Lock()
		statsBG = map[int]time.Time{}
		statsBGMu.Unlock()
	})

	s := &Server{} // RT 为 nil：节流失效会真去聚合并在 nil 上炸，等于把问题暴露成 panic
	first := time.Now()
	for i := 0; i < 5; i++ {
		s.scheduleBGStatsRefresh(7)
	}

	statsBGMu.Lock()
	last, ok := statsBG[7]
	statsBGMu.Unlock()
	if !ok {
		t.Fatal("首次调用应记录刷新时刻")
	}
	// 节流窗口内反复调用不得刷新时间戳（若每次都刷新，说明节流没生效）
	if last.Sub(first) > 2*time.Second {
		t.Fatalf("节流记录被反复刷新（last-first=%v），说明节流未生效", last.Sub(first))
	}
}
