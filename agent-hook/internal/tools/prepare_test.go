package tools

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"wild-work3/main/protocol/chat"
)

func TestPrepareInjectFromSnapshot(t *testing.T) {
	dir := t.TempDir()
	// core 的 manifests.json 快照
	snap := map[string]any{"plugins": map[string]any{
		"p": map[string]any{
			"id": "p", "tools": []map[string]any{
				{"id": "on", "description": "开启", "enable_policy": "default_on"},
				{"id": "off", "description": "关闭"},
			},
		},
	}}
	b, _ := json.Marshal(snap)
	if err := os.WriteFile(filepath.Join(dir, "manifests.json"), b, 0o600); err != nil {
		t.Fatal(err)
	}
	// 用户显式开启 off
	st := NewStore(dir)
	_ = st.SetSwitch("p/off", true)
	req := &chat.GenerateRequest{}
	PrepareInject(req, dir, "")
	if len(req.Tools) != 2 {
		t.Fatalf("应注入 2 个启用工具: %+v", req.Tools)
	}
	names := map[string]bool{}
	for _, x := range req.Tools {
		names[x.Function.Name] = true
	}
	if !names["p__on"] || !names["p__off"] {
		t.Fatalf("工具名不对: %v", names)
	}
	// 幂等：再注入不重复
	PrepareInject(req, dir, "")
	if len(req.Tools) != 2 {
		t.Fatalf("重复注入不应追加: %d", len(req.Tools))
	}
}
