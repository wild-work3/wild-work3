package runtime

// ManifestSnapshot 磁盘快照的写/读回归（P1：core 聚合 manifest 的派生缓存）。

import (
	"os"
	"path/filepath"
	"testing"

	"wild-work3/main/protocol/meta"
)

func TestManifestSnapshotRoundtrip(t *testing.T) {
	data := t.TempDir()
	m := New(t.TempDir(), data)
	m.Register(&Plugin{Met: meta.Manifest{ID: "glm", Version: "2.0.0",
		Tools: []meta.Tool{{ID: "image", Description: "生图", Method: "images.generate"}}}})
	m.Register(&Plugin{Met: meta.Manifest{ID: "agent", Version: "1.0.0"}})

	if err := m.WriteManifestSnapshot(); err != nil {
		t.Fatalf("写快照失败: %v", err)
	}
	path := m.ManifestSnapshotPath()
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("快照文件未落盘: %v", err)
	}

	snap := ReadManifestSnapshot(path)
	if snap == nil {
		t.Fatal("读快照返回 nil")
	}
	if snap.Version != manifestSnapshotVersion || len(snap.Plugins) != 2 {
		t.Fatalf("快照内容不符: version=%d plugins=%d", snap.Version, len(snap.Plugins))
	}
	if snap.Plugins["glm"].Tools[0].ID != "image" {
		t.Fatalf("工具未进快照: %+v", snap.Plugins["glm"].Tools)
	}
}

func TestReadManifestSnapshotMissingOrCorrupt(t *testing.T) {
	if s := ReadManifestSnapshot(filepath.Join(t.TempDir(), "no-such.json")); s != nil {
		t.Fatal("缺失文件应返回 nil")
	}
	bad := filepath.Join(t.TempDir(), "manifests.json")
	_ = os.WriteFile(bad, []byte("{not json"), 0o600)
	if s := ReadManifestSnapshot(bad); s != nil {
		t.Fatal("坏 JSON 应返回 nil")
	}
}
