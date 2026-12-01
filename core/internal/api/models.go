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

// modelInfosOfChannel 返回某渠道的模型明细：内存缓存 → 落盘缓存（≤24h）→ 现拉 → 仅 ID。
// 任何一步失败都不报错，保证 /core/fees 永远能渲染。
func (s *Server) modelInfosOfChannel(ctx context.Context, ch *config.ChannelConfig) []meta.ModelInfo {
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
	if fresh := s.fetchModelInfos(ctx, ch); len(fresh) > 0 {
		return orderInfos(ch, fresh)
	}
	// 现拉失败：回退到「只有 ID」的最小形状（档位为空 = 未声明）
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
