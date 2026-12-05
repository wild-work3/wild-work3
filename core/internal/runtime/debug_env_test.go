package runtime

import (
	"testing"

	"wild-work3/main/protocol/cli"
)

// debugEnv 把统一调试级别显式传给插件子进程（W3-87：三级取代 --trace/--debug 两布尔）。
func TestDebugEnvLevels(t *testing.T) {
	defer cli.SetTraceLevel(cli.TraceOff)

	cases := []struct {
		lvl  cli.TraceLevel
		want []string
	}{
		{cli.TraceOff, nil},
		{cli.TraceOn, []string{"WW3_TRACE=on"}},
		{cli.TraceVerbose, []string{"WW3_TRACE=verbose"}},
	}
	for _, c := range cases {
		cli.SetTraceLevel(c.lvl)
		got := debugEnv()
		if len(got) != len(c.want) {
			t.Fatalf("%v: 期望 %v，实得 %v", c.lvl, c.want, got)
		}
		for i := range c.want {
			if got[i] != c.want[i] {
				t.Fatalf("%v: 期望 %v，实得 %v", c.lvl, c.want, got)
			}
		}
	}
}
