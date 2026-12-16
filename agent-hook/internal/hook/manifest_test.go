package hook

import "testing"

func TestManifestSlotsWithoutGuardTool(t *testing.T) {
	m := Manifest()
	if m.UI == nil || len(m.UI.Main) != 1 || m.UI.Main[0].Entry != "index.html" || len(m.UI.Settings) != 1 || m.UI.Settings[0].Entry != "settings.html" {
		t.Fatalf("UI 插槽错误: %+v", m.UI)
	}
	if len(m.Tools) != 0 {
		t.Fatalf("守卫不应声明工具: %+v", m.Tools)
	}
	for _, method := range m.Capabilities.Control {
		if method == "guard.check" {
			t.Fatal("guard.check 不应声明")
		}
	}
}
