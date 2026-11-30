package webproc

import (
	"testing"

	"wild-work3/main/protocol/cli"
	"wild-work3/main/protocol/meta"
)

func TestValidEntryIndirect(t *testing.T) {
	// entry 合法性由 meta.ValidEntry 保证，这里确认 Slot.Entry 透传与 UI 判断。
	ui := &meta.UI{Main: []meta.Slot{{ID: "a", Title: "A", Entry: "ui/index.html"}}}
	p := Plugin{ID: "x", UI: ui}
	if !p.HasUI() {
		t.Fatal("声明了 slot 应 HasUI")
	}
	none := Plugin{ID: "y"}
	if none.HasUI() {
		t.Fatal("未声明 UI 不应 HasUI")
	}
}

func TestListenLoopbackRejectsNonLoopback(t *testing.T) {
	for _, addr := range []string{"0.0.0.0:0", "[::]:0", "192.168.1.1:0"} {
		if _, _, err := cli.ListenLoopback(addr); err == nil {
			t.Fatalf("ListenLoopback(%q) 应拒绝非回环地址", addr)
		}
	}
}

func TestListenLoopbackDynamicPort(t *testing.T) {
	ln, addr, err := cli.ListenLoopback("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	if addr == "127.0.0.1:0" || addr == "" {
		t.Fatalf("动态端口应已确定，实得 %q", addr)
	}
}
