package api

// 渠道自记统计（`stats.get`）的聚合缓存与后台暖机（W3-77）。
//
// 需求来源：用户明确「core 是常驻进程，应该启动后就开始自动获取相关数据并缓存，
// 不要做成纯 lazy，直到点了配置 tab 才去获取；core 的配置是高频功能，
// 而且涉及多插件聚合，不能纯 lazy」。
//
// `stats.get` 正是这种形态：一次聚合要 spawn 全部声明了该能力的插件进程
// （实测 20 个插件串行 839ms、并发约 300ms），而它是「运行统计」页的核心数据，
// 白天每次刷新都会重跑一遍。所以不能像其它按请求现算的端点那样纯 lazy。
//
// 三段策略（与费率页 models.list 同款「内存 → 旧值兑底 → 后台刷新」）：
//  1. 命中新鲜缓存（TTL 内）→ 直接返回，零进程；
//  2. 过期/缺失 → **立即返回上一份旧值**（有的话）并触发一次后台刷新，
//     绝不让面板为了一个已过期几百毫秒的数字干等；
//  3. 连旧值都没有（首次访问且启动暖机还没完成）→ 才同步现拉一次。
//
// 启动暖机由 app 在 init 之后异步调 ScheduleStatsWarm，不阻塞 core 就绪。

import (
	"sync"
	"time"
)

// statsBuildCount 是「真实聚合被触发次数」的测试探针（W3-77）。
// 用计数而非耗时做断言：耗时受机器负载影响，而「有没有去 spawn 插件」是确定性事实。
var statsBuildCount int64

// statsTTL 是聚合结果的可用时长。取 5 分钟：统计是「运行时事实」而非静态元数据，
// 比 config.schema 的 10 分钟短；又比积分的 10 分钟定时刷新略短，保证面板看到的不滞后。
const statsTTL = 5 * time.Minute

// statsBGStale 旧值仍可作为兑底的年龄上限：超过它就不再拿旧值糊弄用户（等一次现拉）。
const statsBGStale = 30 * time.Minute

// statsBGGap 同一 days 窗口两次后台刷新的最小间隔（避免面板轮询把插件打爆）。
const statsBGGap = 30 * time.Second

// statsCacheEntry 是一份聚合结果及其采集时刻。
type statsCacheEntry struct {
	view    map[string]any
	fetched time.Time
}

// statsCache 按 `days` 分桶缓存（面板只有 1/7/30 等少数窗口，键空间天然很小）。
var (
	statsMu    sync.RWMutex
	statsCache = map[int]statsCacheEntry{}
	statsBG    = map[int]time.Time{} // days -> 上次后台刷新时刻
	statsBGMu  sync.Mutex
)

// cachedChannelStats 返回新鲜缓存（TTL 内）。
func (s *Server) cachedChannelStats(days int) (map[string]any, bool) {
	statsMu.RLock()
	e, ok := statsCache[days]
	statsMu.RUnlock()
	if !ok || time.Since(e.fetched) > statsTTL {
		return nil, false
	}
	return e.view, true
}

// staleChannelStats 返回仍然可用的旧值（TTL~statsBGStale 之间），仅用于兑底展示。
func (s *Server) staleChannelStats(days int) (map[string]any, bool) {
	statsMu.RLock()
	e, ok := statsCache[days]
	statsMu.RUnlock()
	if !ok || time.Since(e.fetched) > statsBGStale {
		return nil, false
	}
	return e.view, true
}

// putChannelStats 写入缓存。
func putChannelStats(days int, v map[string]any) {
	statsMu.Lock()
	statsCache[days] = statsCacheEntry{view: v, fetched: time.Now()}
	statsMu.Unlock()
}

// ScheduleStatsWarm 后台暖一遍统计缓存（core 启动后调一次，不阻塞就绪）。
//
// 选在启动时做的理由同 config.schema 的预热：此刻本来就在大量 spawn 进程取 manifest，
// 顺手把「运行统计」页要的多插件聚合也拉好，用户第一次点开就是毫秒级。
// 单个插件卡住只让该渠道缺一行，不影响其它渠道与 core 就绪。
func (s *Server) ScheduleStatsWarm(days ...int) {
	s.scheduleStatsWarm(nil, days...)
}

// ScheduleStatsWarmThen 同 ScheduleStatsWarm，另在所有窗口暖完后调 onDone。
// 用于「先统计暖机、完成后再起模型预取」：两者共享全局 4 并发闸门，
// 同时开跑会把统计挤到 ~760ms（e2e 实测），而运行统计页首访要求命中暖机缓存。
func (s *Server) ScheduleStatsWarmThen(onDone func(), days ...int) {
	s.scheduleStatsWarm(onDone, days...)
}

// scheduleStatsWarm 同 ScheduleStatsWarm，另在所有窗口暖完后调 onDone（可为 nil）。
//
// 为什么需要 onDone：模型预取（23 个条目）与统计暖机共享全局 4 并发闸门，
// 同时开跑会把统计挤到 ~760ms（e2e 实测），而「运行统计」页首访要求命中暖机缓存。
// 调顺序 = 先统计、暖完再起模型预取。仍全部异步，不阻塞 core 就绪。
func (s *Server) scheduleStatsWarm(onDone func(), days ...int) {
	if len(days) == 0 {
		days = []int{7} // 面板缺省窗口
	}
	var wg sync.WaitGroup
	for _, d := range days {
		if d <= 0 {
			d = 7
		}
		wg.Add(1)
		go func(d int) {
			defer wg.Done()
			if s.Store == nil || s.RT == nil {
				return // 同上：构造不完整的测试 Server 上不跑真实聚合
			}
			v := s.buildChannelStats(d)
			putChannelStats(d, v)
		}(d)
	}
	if onDone != nil {
		go func() { wg.Wait(); onDone() }()
	}
}

// scheduleBGStatsRefresh 触发一次后台刷新（按 days 节流，已有新鲜缓存则跳过）。
func (s *Server) scheduleBGStatsRefresh(days int) {
	if _, fresh := s.cachedChannelStats(days); fresh {
		return
	}
	statsBGMu.Lock()
	if t, ok := statsBG[days]; ok && time.Since(t) < statsBGGap {
		statsBGMu.Unlock()
		return // 刚起过一次，别把插件打成一串进程
	}
	statsBG[days] = time.Now()
	statsBGMu.Unlock()

	go func() {
		// Store/RT 为空只出现在构造不完整的测试 Server 上（真实路径在 init 后一定就绪）。
		// 判空而不是依赖调用方：后台 goroutine 里的 panic 会直接干掉整个进程，
		// 它比一次“未刷新”严重得多（本轮实测：一个未完整的 Server 把整个 api 包测试打崩）。
		if s.Store == nil || s.RT == nil {
			return
		}
		v := s.buildChannelStats(days)
		putChannelStats(days, v)
	}()
}

// ClearStatsCache 清空统计缓存（插件装卸/升级后调用，与 runtime.ClearCache 同步语义）。
func ClearStatsCache() {
	statsMu.Lock()
	statsCache = map[int]statsCacheEntry{}
	statsMu.Unlock()
}
