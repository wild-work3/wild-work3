package runtime

import (
	"testing"

	"wild-work3/main/protocol/cli"
)

// TestDebugEnvPropagatesToPlugins 锁定 W3-84：`--debug` / `--trace` 是两个独立开关，
// 但都要显式带给插件子进程——否则插件即使实现了也收不到，「全链透传」就是空话。
func TestDebugEnvPropagatesToPlugins(t *testing.T) {
	cli.SetDebug(false)
	cli.SetTrace(false)
	defer cli.SetDebug(false)
	if got := debugEnv(); len(got) != 0 {
		t.Fatalf("默认应为空: %v", got)
	}
	cli.SetDebug(true)
	if got := debugEnv(); len(got) != 1 || got[0] != "WW3_DEBUG=1" {
		t.Fatalf("debug 未透传: %v", got)
	}
	cli.SetTrace(true)
	if got := debugEnv(); len(got) != 2 {
		t.Fatalf("trace+debug 应各一条: %v", got)
	}
}
