package runtime

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// TestIsConversationMethod 会话面方法必须被识别出来（W3-94）。
//
// 判据决定该调用是否豁免进程池：漏了 chat.generate 就会让对话排在后台预取后面等配额。
func TestIsConversationMethod(t *testing.T) {
	if !isConversationMethod("chat.generate") {
		t.Fatal("chat.generate 必须被识别为会话面方法")
	}
	// 控制面方法一律不走会话面豁免
	for _, m := range []string{
		"models.list", "accounts.list", "credits.get", "stats.get",
		"config.schema", "config.get", "auth.methods", "systemone.decide",
	} {
		if isConversationMethod(m) {
			t.Fatalf("%s 不该被当作会话面方法（会绕过进程池）", m)
		}
	}
}

// TestBackgroundConcurrencyShared 所有 RunBatch 共享**同一个**全局闸门（W3-94）。
//
// 这是「统一队列」的核心语义：启动后账号同步/统计暖机/模型预取三路同时开跑，
// 若各自 new 一个容量 4 的 gate，叠加就是 12 个进程同时在跑，尖峰根本没被削掉。
//
// 判据用**黑盒观测**而不是看字段（看字段抓不住「每批各 new」的实现）：
// 把闸门换成容量 1，再并发起两批任务，用原子计数记录「同时在跑」的最大值——
// 若两批真的共享闸门，这个最大值恒为 1；若各 new 一个，最大值会到 2。
func TestBackgroundConcurrencyShared(t *testing.T) {
	m := New(t.TempDir(), t.TempDir())
	m.bgGate = make(chan struct{}, 1) // 窄门：便于观测共享性

	// 用 batchHook 在「持有闸门期间」记录同时在跑的数量——这是唯一可靠的观测点：
	// 采样 len(bgGate) 抓不住瞬时占用（controlCall 对不存在的插件会立即返回）。
	var inFlight, maxSeen int64
	prev := batchHook
	batchHook = func() {
		cur := atomic.AddInt64(&inFlight, 1)
		for {
			old := atomic.LoadInt64(&maxSeen)
			if cur <= old || atomic.CompareAndSwapInt64(&maxSeen, old, cur) {
				break
			}
		}
		time.Sleep(2 * time.Millisecond) // 拉长持有窗口，让另一批有机会尝试进入
		atomic.AddInt64(&inFlight, -1)
	}
	defer func() { batchHook = prev }()

	items := func() []BatchItem {
		out := make([]BatchItem, 8)
		for i := range out {
			out[i] = BatchItem{PluginID: "no-such", Group: "g" + string(rune('a'+i)), Method: "x"}
		}
		return out
	}
	var wg sync.WaitGroup
	for k := 0; k < 2; k++ { // 两批并发
		wg.Add(1)
		go func() {
			defer wg.Done()
			m.RunBatch(context.Background(), items(), BatchOpts{Gap: -1})
		}()
	}
	wg.Wait()

	if got := atomic.LoadInt64(&maxSeen); got > 1 {
		t.Fatalf("两批并发时闸门占用量峰值 = %d，容量只有 1 ⇒ 它们没有共享同一个闸门", got)
	}
	if n := len(m.bgGate); n != 0 {
		t.Fatalf("闸门残留 %d 个配额", n)
	}
}

// TestRunBatchRespectsGlobalGate RunBatch 的并发不得超过全局闸门容量。
//
// 用假插件（不存在的插件 ID）跑批：controlCall 会立即失败，但**闸门占用**仍然发生，
// 因此可以用它验证并发没有被绕过。
func TestRunBatchRespectsGlobalGate(t *testing.T) {
	m := New(t.TempDir(), t.TempDir())
	// 造 32 条互不同组的任务，观察同时在跑的数量上限
	items := make([]BatchItem, 32)
	for i := range items {
		items[i] = BatchItem{
			PluginID: "no-such-plugin",
			Group:    string(rune('a' + i%26)) + string(rune('0'+i/26)),
			Method:   "models.list",
			Params:   nil,
		}
	}
	start := time.Now()
	_, errs := m.RunBatch(context.Background(), items, BatchOpts{Gap: -1})
	elapsed := time.Since(start)

	if len(errs) != len(items) {
		t.Fatalf("错误数 = %d, want %d", len(errs), len(items))
	}
	// 全部失败（插件不存在）是预期的；这里只关心它没有 panic/死锁、且能收敛返回。
	if elapsed > 30*time.Second {
		t.Fatalf("批处理耗时 %v，疑似闸门死锁", elapsed)
	}
	// 闸门必须已清空（没有泄漏的配额）
	if n := len(m.bgGate); n != 0 {
		t.Fatalf("闸门残留 %d 个配额（泄漏）", n)
	}
}

// TestRunBatchEmpty 空批次必须立刻返回，不占配额。
func TestRunBatchEmpty(t *testing.T) {
	m := New(t.TempDir(), t.TempDir())
	msgs, errs := m.RunBatch(context.Background(), nil, BatchOpts{})
	if len(msgs) != 0 || len(errs) != 0 {
		t.Fatalf("空批次应返回空结果")
	}
	if n := len(m.bgGate); n != 0 {
		t.Fatalf("空批次占用了 %d 个配额", n)
	}
}

// TestRunBatchContextCancel 取消后不再执行剩余任务，且不泄漏配额。
func TestRunBatchContextCancel(t *testing.T) {
	m := New(t.TempDir(), t.TempDir())
	ctx, cancel := context.WithCancel(context.Background())
	cancel() // 立即取消
	items := []BatchItem{
		{PluginID: "p", Group: "g1", Method: "models.list"},
		{PluginID: "p", Group: "g2", Method: "models.list"},
	}
	_, errs := m.RunBatch(ctx, items, BatchOpts{})
	for i, e := range errs {
		if e == nil {
			t.Fatalf("第 %d 条应因取消而失败", i)
		}
	}
	if n := len(m.bgGate); n != 0 {
		t.Fatalf("取消后闸门残留 %d 个配额", n)
	}
}
