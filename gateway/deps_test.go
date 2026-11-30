package main

// gateway 的依赖边界断言（W3-37 定案 3 已修正，UI 平台化）。
//
// Pass A 默认表（developer→system + 出站脱敏 sanitize）由 gateway 执行，故 gateway 必须链接
// ruleset（内嵌 default_rules.json）；不再向 core 拉取（那带来启动期 HTTP 空转与无谓耦合）。
// Pass B 的 channel 规则仍由 core 拥有用户段（config.json rules 段），gateway 只读本地合并。
// 用 go list 现算依赖闭包，比翻 import 语句可靠（间接导入也算）。

import (
	"os/exec"
	"strings"
	"testing"
)

// depClosure 用 go list 现算依赖闭包（间接导入也算），比翻 import 语句可靠。
func depClosure(t *testing.T, pkg string) []string {
	t.Helper()
	out, err := exec.Command("go", "list", "-deps", pkg).CombinedOutput()
	if err != nil {
		t.Fatalf("go list -deps %s: %v\n%s", pkg, err, out)
	}
	return strings.Fields(string(out))
}

// TestGatewayLinksRulesDefaults 正向确认：Pass A 默认表由 gateway 内嵌并执行，必须链接 ruleset。
func TestGatewayLinksRulesDefaults(t *testing.T) {
	want := "wild-work3/main/rules/ruleset"
	for _, dep := range depClosure(t, ".") {
		if dep == want {
			return
		}
	}
	t.Fatalf("gateway 应链接规则默认表 %s（Pass A 执行位置）", want)
}

// TestGatewayLinksRulesEngine 反向确认：引擎本身是稳定代码，gateway 需要它在入站 map 上跑 Pass A。
func TestGatewayLinksRulesEngine(t *testing.T) {
	want := "wild-work3/main/rules"
	for _, dep := range depClosure(t, ".") {
		if dep == want {
			return
		}
	}
	t.Fatalf("gateway 应链接规则引擎 %s（Pass A 执行位置）", want)
}
