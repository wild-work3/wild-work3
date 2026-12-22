package tools

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"wild-work3/main/protocol/chat"
	"wild-work3/main/protocol/meta"
)

// PrepareInject 把已启用的工具声明注入请求的 tools[]（W3-95）。
//
// 幂等：按 name 去重，已有同名工具不重复追加。工具定义只用「名称/描述/参数 Schema」，
// 调用方式是 HTTP POST /tools/<plugin>/<tool>（写进 description）。
// 注入失败（core 不可达等）静默跳过，不阻断请求。
func PrepareInject(req *chat.GenerateRequest, dataDir, coreURL string) {
	if req == nil {
		return
	}
	store := NewStore(dataDir)
	sw := store.Switches()
	ms := loadManifestSnapshot(dataDir)
	if len(ms) == 0 && coreURL != "" {
		// 快照缺失时退回 core 内部回环 API（不阻断：拿不到就不注入）。
		client := &http.Client{Timeout: 3 * time.Second}
		resp, err := client.Get(strings.TrimRight(coreURL, "/") + "/internal/plugins")
		if err != nil {
			return
		}
		defer resp.Body.Close()
		if resp.StatusCode != 200 || json.NewDecoder(resp.Body).Decode(&ms) != nil {
			return
		}
	}
	have := map[string]bool{}
	for _, t := range req.Tools {
		have[t.Function.Name] = true
	}
	for _, it := range ms {
		for _, t := range it.Manifest.Tools {
			policy := t.EffectiveEnablePolicy()
			on := policy != meta.ToolRequiredDefaultOff
			if v, ok := sw[it.PluginID+"/"+t.ID]; ok && policy != meta.ToolRequired {
				on = v
			}
			if !on {
				continue
			}
			name := it.PluginID + "__" + t.ID
			if have[name] {
				continue
			}
			var def chat.Tool
			def.Type = "function"
			def.Function.Name = name
			desc := t.Description
			if desc == "" {
				desc = t.ID
			}
			def.Function.Description = desc + "（调用方式：POST /tools/" + it.PluginID + "/" + t.ID + "）"
			def.Function.Parameters = t.JSONSchema()
			req.Tools = append(req.Tools, def)
			have[name] = true
		}
	}
}

// loadManifestSnapshot 读 core 写盘的聚合 manifest 快照（<data>/manifests.json，W3-58）。
// 读不到/坏 JSON 返回 nil（调用方回退 HTTP 或跳过注入）。
func loadManifestSnapshot(dataDir string) []coreManifest {
	b, err := os.ReadFile(filepath.Join(dataDir, "manifests.json"))
	if err != nil {
		return nil
	}
	var snap struct {
		Plugins map[string]json.RawMessage `json:"plugins"`
	}
	if json.Unmarshal(b, &snap) != nil {
		return nil
	}
	out := make([]coreManifest, 0, len(snap.Plugins))
	for id, raw := range snap.Plugins {
		var m meta.Manifest
		if json.Unmarshal(raw, &m) == nil {
			out = append(out, coreManifest{PluginID: id, Manifest: m})
		}
	}
	return out
}
