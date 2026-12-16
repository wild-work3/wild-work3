// models.go 模型明细（含思考档位）的取用与缓存。
//
// 背景（W3-32）：渠道插件的 `models.list` 会带上游目录**显式声明**的思考档位
// （`efforts` / `default_effort` / `can_disable_thinking`，见 meta.ModelInfo）。
// 但 core 的 `ChannelConfig.Models` 只落盘 ID 字符串列表（路由与面板计数都用它，
// 不该为档位改结构），所以档位明细走这里的三级取用（W3-60 第二轮提速）：
//
//	① 内存缓存（`models.list` 刷新 / 渠道 test / 面板请求时顺手回填，TTL 见下）
//	② 落盘缓存（`<data>/models-cache.json`）：内存未命中时先读盘，≤24h 直接展示并回填内存，
//	  数据偏旧（>1h）另起后台静默刷新（按插件节流，不阻塞响应）——
//	  这是应用户要求加的磁盘缓存，推翻 W3-32「刻意不落盘」的取舍：重启后费率页
//	  不该再为展示等一轮全渠道 IPC，展示允许略旧，新鲜度由后台刷新与手动「刷新」保证。
//	③ 都没有 → 现拉一次 `models.list`（控制面一次性进程），成功即写盘
//
// 拿不到就如实报「未声明」（nil），绝不臆造（R49）。
package api

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"sync"
	"time"

	"wild-work3/main/core/internal/config"
	"wild-work3/main/core/internal/runtime"
	"wild-work3/main/protocol/meta"
)

// modelInfoTTL 档位明细的内存缓存时长。取 10 分钟与 scheduler 的积分刷新同量级：
// 上游目录变动不频繁，但面板不该为每次渲染都 spawn 一轮插件进程。
const modelInfoTTL = 10 * time.Minute

// modelDiskTTL 落盘明细的可信展示时长：≤24h 直接展示，超过则不用（等现拉）。
const modelDiskTTL = 24 * time.Hour

// modelBGStale 落盘数据超过该年龄就安排一次后台静默刷新（不阻塞展示）。
// 取 1h：重启后短时间内打开费率页不会无感打上游（W3-42）。
const modelBGStale = time.Hour

// modelBGGap 同一插件两次后台刷新的最小间隔（渠道凭据失效时避免反复空跑上游）。
const modelBGGap = 30 * time.Minute

// modelInfoEntry 缓存条目（pluginID + 模型 ID → 明细）。
type modelInfoEntry struct {
	Info     meta.ModelInfo
	Fetched  time.Time
	PluginID string
}

// modelInfoCache 按「插件 ID + 模型 ID」索引档位明细。
//
// 键必须掺插件 ID：同一模型 ID 可能被多个插件声明（如 gpt-6 出现在 chatgpt 与
// custom-api 两个渠道），档位归插件所有，不能按模型名去重。
var modelInfoCache = struct {
	sync.RWMutex
	m map[string]modelInfoEntry
}{m: map[string]modelInfoEntry{}}

func modelInfoKey(pluginID, modelID string) string { return pluginID + "\x00" + modelID }

// ---- 落盘缓存（W3-60 第二轮） ----
// 形状：{"v":1,"plugins":{"<pluginID>":{"fetched":RFC3339,"models":[ModelInfo…]}}}
// 按插件分桶：一插件可承载多渠道实例（workbuddy 双区等），models.list 是插件级调用，归属按插件。
type modelCacheFile struct {
	V       int                         `json:"v"`
	Plugins map[string]modelCachePlugin `json:"plugins"`
}

type modelCachePlugin struct {
	Fetched time.Time        `json:"fetched"`
	Models  []meta.ModelInfo `json:"models"`
}

func modelCachePath(dataDir string) string { return dataDir + "/models-cache.json" }

// modelDiskMu 保护「读文件 → 改内存结构 → 写回」的并发（feesView 会并发取各渠道明细）。
var modelDiskMu sync.Mutex

// persistModelCache 把一次 `models.list` 结果落盘（原子写 tmp+rename；文件不含凭据，0600 从严）。
func persistModelCache(dataDir, pluginID string, ms []meta.ModelInfo) {
	if dataDir == "" || pluginID == "" || len(ms) == 0 {
		return
	}
	modelDiskMu.Lock()
	defer modelDiskMu.Unlock()
	f := modelCacheFile{V: 1, Plugins: map[string]modelCachePlugin{}}
	if b, err := os.ReadFile(modelCachePath(dataDir)); err == nil {
		_ = json.Unmarshal(b, &f) // 坏文件视同空缓存，成功刷新后重写
	}
	if f.Plugins == nil {
		f.Plugins = map[string]modelCachePlugin{}
	}
	f.Plugins[pluginID] = modelCachePlugin{Fetched: time.Now(), Models: ms}
	b, err := json.MarshalIndent(f, "", " ")
	if err != nil {
		return
	}
	tmp := modelCachePath(dataDir) + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return
	}
	_ = os.Rename(tmp, modelCachePath(dataDir))
}

// diskModelInfos 读某插件的落盘明细（文件缺失/坏 JSON 返回 false）。
func diskModelInfos(dataDir, pluginID string) ([]meta.ModelInfo, time.Time, bool) {
	if dataDir == "" || pluginID == "" {
		return nil, time.Time{}, false
	}
	modelDiskMu.Lock()
	defer modelDiskMu.Unlock()
	b, err := os.ReadFile(modelCachePath(dataDir))
	if err != nil {
		return nil, time.Time{}, false
	}
	var f modelCacheFile
	if json.Unmarshal(b, &f) != nil || f.Plugins == nil {
		return nil, time.Time{}, false
	}
	p, ok := f.Plugins[pluginID]
	if !ok || len(p.Models) == 0 {
		return nil, time.Time{}, false
	}
	return p.Models, p.Fetched, true
}

// bgMu/bgLast 后台刷新节流（同插件 modelBGGap 内只起一次）。
var (
	bgMu   sync.Mutex
	bgLast = map[string]time.Time{}
)

// cacheModelInfos 把一次 `models.list` 的结果写进缓存（批量，一次加锁）。
func cacheModelInfos(pluginID string, ms []meta.ModelInfo) {
	if pluginID == "" || len(ms) == 0 {
		return
	}
	now := time.Now()
	modelInfoCache.Lock()
	defer modelInfoCache.Unlock()
	for _, m := range ms {
		if m.ID == "" {
			continue
		}
		modelInfoCache.m[modelInfoKey(pluginID, m.ID)] = modelInfoEntry{Info: m, Fetched: now, PluginID: pluginID}
	}
}

// cachedModelInfo 查缓存（过期视同未命中）。
func cachedModelInfo(pluginID, modelID string) (meta.ModelInfo, bool) {
	modelInfoCache.RLock()
	e, ok := modelInfoCache.m[modelInfoKey(pluginID, modelID)]
	modelInfoCache.RUnlock()
	if !ok || time.Since(e.Fetched) > modelInfoTTL {
		return meta.ModelInfo{}, false
	}
	return e.Info, true
}

// fetchModelInfos 现拉一次插件的 `models.list`（控制面调用，失败返回 nil），成功即写盘。
//
// 失败不报错：档位是**展示增强**，拉不到就退化成「未声明」，绝不能因此让
// `/core/fees` 或 `/v1/models` 整体 500。
func (s *Server) fetchModelInfos(ctx context.Context, ch *config.ChannelConfig) []meta.ModelInfo {
	if s.RT == nil || ch == nil {
		return nil
	}
	res, err := s.RT.Call(ctx, ch.PluginID, "models.list", map[string]any{"config": s.chCfg(ch)})
	if err != nil {
		Logf("拉取渠道 %s 模型明细失败（档位将显示为未声明）: %v", ch.ID, err)
		return nil
	}
	var payload struct {
		Models []meta.ModelInfo `json:"models"`
	}
	if err := json.Unmarshal(res.Result, &payload); err != nil {
		return nil
	}
	cacheModelInfos(ch.PluginID, payload.Models)
	persistModelCache(s.DataDir, ch.PluginID, payload.Models)
	return payload.Models
}

// feesInfos 费率页专用：**只用缓存、永不阻塞**（对齐旧版 FeesInfo「面板秒开」语义）。
// 内存 → 落盘（≤24h，并回填内存）；都没有 → 返回仅 ID + 强制后台刷新（下次请求看到新值）。
// 返回 fetched 供前端展示「明细上次更新」；内存命中时用磁盘时间戳补充。
func (s *Server) feesInfos(ch *config.ChannelConfig) ([]meta.ModelInfo, time.Time) {
	if ch == nil || len(ch.Models) == 0 {
		return nil, time.Time{}
	}
	// 全部命中内存缓存就不发 IPC
	hit := make([]meta.ModelInfo, 0, len(ch.Models))
	miss := false
	for _, id := range ch.Models {
		if mi, ok := cachedModelInfo(ch.PluginID, id); ok {
			hit = append(hit, mi)
		} else {
			miss = true
			break
		}
	}
	if !miss {
		_, fetched, _ := diskModelInfos(s.DataDir, ch.PluginID) // fetched 仅展示用途，拿不到就空
		return hit, fetched
	}
	// 落盘兑底：≤24h 直接展示并回填内存，偏旧另起后台刷新
	if ms, fetched, ok := diskModelInfos(s.DataDir, ch.PluginID); ok && len(ms) > 0 && time.Since(fetched) < modelDiskTTL {
		cacheModelInfos(ch.PluginID, ms)
		s.scheduleBGModelRefresh(ch, time.Since(fetched))
		return orderInfos(ch, ms), fetched
	}
	// 冷启动/缓存过期：立即返回仅 ID，后台静默拉取（旧版「首次加载且无缓存：异步拉取」同款）
	s.scheduleBGModelRefresh(ch, modelBGStale+time.Minute) // 超过阈值强制触发
	return orderInfos(ch, nil), time.Time{}
}

// orderInfos 把插件返回的明细按渠道 `Models` 的 ID 顺序重排（多出的丢弃，缺的补 ID-only）。
func orderInfos(ch *config.ChannelConfig, ms []meta.ModelInfo) []meta.ModelInfo {
	byID := make(map[string]meta.ModelInfo, len(ms))
	for _, mi := range ms {
		if mi.ID != "" {
			byID[mi.ID] = mi
		}
	}
	out := make([]meta.ModelInfo, 0, len(ch.Models))
	for _, id := range ch.Models {
		if mi, ok := byID[id]; ok {
			out = append(out, mi)
		} else {
			out = append(out, meta.ModelInfo{ID: id})
		}
	}
	return out
}

// scheduleBGModelRefresh 落盘数据偏旧（>modelBGStale）时后台静默刷新一次。
// 按插件节流（modelBGGap），失败静默——下次打开费率页还会再试。
func (s *Server) scheduleBGModelRefresh(ch *config.ChannelConfig, age time.Duration) {
	if age < modelBGStale {
		return
	}
	bgMu.Lock()
	key := ch.PluginID + "\x00" + ch.ID // 按渠道实例节流：同插件多实例（qoder 三区等）各自要刷新，不能互相挤掉
	if t, ok := bgLast[key]; ok && time.Since(t) < modelBGGap {
		bgMu.Unlock()
		return
	}
	bgLast[key] = time.Now()
	bgMu.Unlock()
	chCopy := *ch // 避免引用配置快照被后续 Update 改动
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), runtime.DefaultTimeout)
		defer cancel()
		if ms := s.fetchModelInfos(ctx, &chCopy); len(ms) > 0 {
			Logf("渠道 %s 模型明细已后台刷新（%d 个）", ch.ID, len(ms))
		}
	}()
}

// modelInfosOfChannel 返回某渠道的模型明细：内存缓存 → 落盘缓存（≤24h）→ **仅 ID**。
//
// ⚠ 这是**纯读路径**：绝不在请求里现场拉取 `models.list`（W3-93 用户定案）。
// 拉取归启动预取（ScheduleModelsWarm）与手动「刷新」（/models/refresh）。
// 缓存未就绪时如实返回「仅 ID」形状，不等待、不阻塞——第二次调用就齐了。
func (s *Server) modelInfosOfChannel(_ context.Context, ch *config.ChannelConfig) []meta.ModelInfo {
	if ch == nil || len(ch.Models) == 0 {
		return nil
	}
	// 全部命中内存缓存就不发 IPC（面板渲染是高频路径）
	hit := make([]meta.ModelInfo, 0, len(ch.Models))
	miss := false
	for _, id := range ch.Models {
		if mi, ok := cachedModelInfo(ch.PluginID, id); ok {
			hit = append(hit, mi)
		} else {
			miss = true
			break
		}
	}
	if !miss {
		return hit
	}
	// 落盘兑底：≤24h 直接展示并回填内存（本会话不再反复 spawn），数据偏旧另起后台刷新
	if ms, fetched, ok := diskModelInfos(s.DataDir, ch.PluginID); ok && len(ms) > 0 && time.Since(fetched) < modelDiskTTL {
		cacheModelInfos(ch.PluginID, ms)
		s.scheduleBGModelRefresh(ch, time.Since(fetched))
		return orderInfos(ch, ms)
	}
	// 缓存未就绪：返回「只有 ID」的最小形状（档位为空 = 未声明）。
	// 刻意**不**在这里现拉——读路径负责读，拉取归启动预取与周期刷新。
	out := make([]meta.ModelInfo, 0, len(ch.Models))
	for _, id := range ch.Models {
		if mi, ok := cachedModelInfo(ch.PluginID, id); ok {
			out = append(out, mi)
			continue
		}
		out = append(out, meta.ModelInfo{ID: id})
	}
	return out
}

// modelInfoOf 取单个模型明细（供 /v1/models 与 /core/fees 逐行填充）。
func (s *Server) modelInfoOf(ctx context.Context, ch *config.ChannelConfig, modelID string) meta.ModelInfo {
	if mi, ok := cachedModelInfo(ch.PluginID, modelID); ok {
		return mi
	}
	for _, mi := range s.modelInfosOfChannel(ctx, ch) {
		if mi.ID == modelID {
			return mi
		}
	}
	return meta.ModelInfo{ID: modelID}
}

// ---- 启动预取（W3-93）----
//
// 背景：`/models/detail` 原本在缓存未命中时**同步现拉** `models.list`（要 spawn 插件进程），
// 于是「查模型列表」这个纯读取操作承担了拉取工作：
//   - gateway `/v1/models` 并发查 18 个渠道时，冷缓存会把插件进程全部拉起，
//     一旦累计超时就成批丢渠道（W3-92 现场：245 → 36 条，raccoon/glm/traework 全消失）；
//   - 面板每开一次费率页也在做同样的事。
//
// 改为**读路径不拉取**（用户定案）：
//   1. core 启动后立即**后台串行**依次对各渠道拉 `models.list`，结果进内存 + 落盘缓存；
//   2. 查询接口（`/models/detail`、`/v1/models`）**只读缓存**，未命中就返回现有的
//      「仅 ID」形状，不等、不拉、不阻塞；
//   3. 缓存新鲜度由后台周期刷新维持，用户手动「刷新」仍走 `/models/refresh`（显式动作）。
//
// 刻意**不做等待机制**：首次启动缓存未建全时，用户调用只看到不完整列表——
// 这比让接口挂住几十秒好得多，且第二次调用就齐了。

// modelsRefreshInterval 后台周期刷新间隔。上游目录变动不频繁，30 分钟足够；
// 与 modelInfoTTL（10min）配合：TTL 到期后若没赶上周期刷新，退化为「仅 ID」，不影响正确性。
const modelsRefreshInterval = 30 * time.Minute

// ScheduleModelsWarm 启动后台预取：立即跑一轮，之后每 modelsRefreshInterval 再跑一轮。
//
// 串行 + 小间隔（不是并发）：目标是**让缓存有数据**，不是尽快填满；
// 并发拉起会让冷启动的进程压力陡增，而预取本来就发生在用户还没操作的时候。
func (s *Server) ScheduleModelsWarm() {
	if s.Store == nil || s.RT == nil {
		return // 构造不完整的测试 Server 上不跑真实 IPC
	}
	go func() {
		s.prefetchModelsOnce()
		t := time.NewTicker(modelsRefreshInterval)
		defer t.Stop()
		for range t.C {
			s.prefetchModelsOnce()
		}
	}()
}

// prefetchModelsOnce 串行把所有启用渠道的 models.list 拉一遍并写缓存。
func (s *Server) prefetchModelsOnce() {
	defer func() {
		// 后台 goroutine 里宁可少刷一轮，也不能让 panic 打崩 core 进程。
		if rec := recover(); rec != nil {
			Logf("模型预取异常退出（已忽略）: %v", rec)
		}
	}()
	cfg := s.Store.Get()
	chans := make([]*config.ChannelConfig, 0, len(cfg.Channels))
	for _, ch := range cfg.Channels {
		// 只要渠道启用就必须拉：`models` 为空不等于「没东西可拉」——恰恰相反，
		// 空列表的渠道（实测 dist 的 workbuddyai / qodercom）正是 models.list 还没跑过，
		// 按「len(Models)>0」过滤会让它们永远不被预取，/v1/models 里永远没有它们。
		// 有没有「models.list」能力不由这里判：走 RunBatch 失败就跳过（静默）。
		if ch != nil && ch.Enabled && ch.PluginID != "" {
			chans = append(chans, ch)
		}
	}
	// 收集需要拉取的渠道（已新鲜的跳过，避免周期刷新对同一上游反复 spawn）。
	items := make([]runtime.BatchItem, 0, len(chans))
	owners := make([]*config.ChannelConfig, 0, len(chans))
	for _, ch := range chans {
		if s.modelsFresh(ch) {
			continue
		}
		chCopy := *ch // 配置快照可能被后续 Update 改动，取副本
		owners = append(owners, &chCopy)
		items = append(items, runtime.BatchItem{
			PluginID: ch.PluginID,
			Group:    ch.ID, // 同渠道实例串行、不同实例并发（W3-24 的真约束是"同一上游别瞬间打一堆"）
			Method:   "models.list",
			Params:   map[string]any{"config": s.chCfg(&chCopy)},
		})
	}
	if len(items) == 0 {
		return
	}
	// 走统一的 RunBatch：并发上限与账号同步/统计暖机共享同一个全局闸门（W3-94）。
	ctx, cancel := context.WithTimeout(context.Background(), runtime.ChatTimeout)
	defer cancel()
	msgs, errs := s.RT.RunBatch(ctx, items, runtime.BatchOpts{})
	for i := range msgs {
		if errs[i] != nil {
			// 不静默：单个渠道失败不影响其余，但不能没有痕迹——
			// 否则上游凭据失效时线上只会看到「/v1/models 缺了这一批」无从定位。
			Logf("模型预取失败：%s: %v", owners[i].ID, errs[i])
			continue // 下次周期刷新还会再试
		}
		var payload struct {
			Models []meta.ModelInfo `json:"models"`
		}
		if json.Unmarshal(msgs[i].Result, &payload) != nil || len(payload.Models) == 0 {
			continue
		}
		ch := owners[i]
		cacheModelInfos(ch.PluginID, payload.Models)
		persistModelCache(s.DataDir, ch.PluginID, payload.Models)
		// 拉到了也要回写 ch.Models：空列表的渠道就是靠这一步才有「已知模型」，
		// 否则下轮 modelsFresh 仍会因 Models 为空而再次拉（周期刷新变成空转）。
		if len(ch.Models) == 0 {
			ids := make([]string, 0, len(payload.Models))
			for _, m := range payload.Models {
				if m.ID != "" {
					ids = append(ids, m.ID)
				}
			}
			if len(ids) > 0 {
				id := ch.ID
				_ = s.Store.Update(func(c *config.Config) error {
					for _, x := range c.Channels {
						if x.ID == id && len(x.Models) == 0 {
							x.Models = ids
						}
					}
					return nil
				})
			}
		}
		Logf("模型预取：%s %d 个", ch.ID, len(payload.Models))
	}
}

// modelsFresh 报告某渠道的明细缓存是否仍在 TTL 内（全部模型 ID 都命中）。
//
// 无模型列表（Models 为空）**不是**「新鲜」：那是「还没拉过」。
// 之前这里直接 return true，合上 prefetch 里「len(Models)>0」的过滤，
// 空列表渠道就永远不会被预取（W3-93 要解决的正是这类）。
// 改判据：Models 为空时，落盘缓存里有该插件的 fetched 且还在 TTL 内才算新鲜。
func (s *Server) modelsFresh(ch *config.ChannelConfig) bool {
	if ch == nil {
		return true
	}
	if len(ch.Models) == 0 {
		// 用落盘缓存里的 fetched 当「拉过」的事实（内存里没存 fetched，盘上有）。
		// ⚠ 桶是**插件级**的（`models-cache.json` 按 pluginID 分桶）；同一插件多实例
		// （qoder 三区 / workbuddy 双区）共享一个桶，所以「桶新鲜」不等于「这个实例拉过」：
		// 实测 qodercom 被 qodercn/qoder 的桶顶着，永远不进预取（models=0）。
		// 判据得看桶里有没有**本实例前缀**的模型——没有就是没拉过。
		ms, fetched, ok := diskModelInfos(s.DataDir, ch.PluginID)
		if !ok || time.Since(fetched) >= modelInfoTTL {
			return false
		}
		prefix := ch.ID + "/"
		for _, m := range ms {
			if strings.HasPrefix(m.ID, prefix) {
				return true
			}
		}
		return false
	}
	for _, id := range ch.Models {
		if _, ok := cachedModelInfo(ch.PluginID, id); !ok {
			return false
		}
	}
	return true
}
