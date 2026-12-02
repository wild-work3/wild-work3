package meta

import (
	"encoding/json"
	"testing"
)

func TestManifestDefaultChannelsRoundTrip(t *testing.T) {
	original := Manifest{ID: "provider", DefaultChannels: []DefaultChannel{{ID: "provider", Name: "Provider", Config: map[string]any{"region": "auto"}}}}
	data, err := json.Marshal(original)
	if err != nil {
		t.Fatal(err)
	}
	var decoded Manifest
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatal(err)
	}
	if len(decoded.DefaultChannels) != 1 || decoded.DefaultChannels[0].ID != "provider" || decoded.DefaultChannels[0].Name != "Provider" || decoded.DefaultChannels[0].Config["region"] != "auto" {
		t.Fatalf("invalid declaration: %+v", decoded.DefaultChannels)
	}
}

// TestManifestFreeChannels 锁住 W3-78 的「开箱即用免费通道」声明：
// 只有显式 Free:true 且 ID 非空的实例才算，其余（含空 ID）一律不进集合。
func TestManifestFreeChannels(t *testing.T) {
	m := Manifest{DefaultChannels: []DefaultChannel{
		{ID: "chatgpt"},
		{ID: "chatgpt-anon", Free: true},
		{ID: "  spaced  ", Free: true},
		{ID: "", Free: true},   // 空 ID 不算（否则集合里会出现 ""，任何渠道都能匹配上）
	}}
	free := m.FreeChannelIDs()
	if len(free) != 2 {
		t.Fatalf("FreeChannelIDs 应只有 2 个，得到 %v", free)
	}
	for _, want := range []string{"chatgpt-anon", "spaced"} {
		if !free[want] {
			t.Fatalf("%q 应被识别为免费通道，得到 %v", want, free)
		}
	}
	if free["chatgpt"] {
		t.Fatal("未声明 Free 的实例不该进集合")
	}
}

// TestManifestFreeChannelsAbsent 无声明时返回 nil（调用方用 len()>0 判断，nil 即「本插件没有免费通道」）。
func TestManifestFreeChannelsAbsent(t *testing.T) {
	if got := (&Manifest{}).FreeChannelIDs(); got != nil {
		t.Fatalf("无免费通道时应返回 nil，得到 %v", got)
	}
}
