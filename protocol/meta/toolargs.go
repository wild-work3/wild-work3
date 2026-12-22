package meta

// 工具参数解析/渲染（W3-96）：manifest.tools[].params 是紧凑参数表。
// 这些辅助函数是契约的参考实现，供插件 CLI（`tool` 命令）与宿主（agent-hook）共用，
// 避免两边各写一套解析而漂移。

import (
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
)

// ParseToolArgs 把 `tool --command <id> --` 之后的 argv 按参数表解析成 params map。
//
// 规则（PLUGIN_TOOLS.md §1.1）：
//   - 开关名即参数名：`--name value`；布尔 `--name`（true）/ `--name=false`；
//   - string[] / file[] 同名开关重复出现、保序、不切逗号；
//   - json 类型把值当 JSON 文本解析；
//   - 未知参数/缺少值/缺必填/类型不符 → error（调用方报 bad_params，退出码非 0）。
func ParseToolArgs(pt map[string]ToolParam, args []string) (map[string]any, error) {
	out := map[string]any{}
	for i := 0; i < len(args); i++ {
		a := args[i]
		if !strings.HasPrefix(a, "--") || a == "--" {
			return nil, fmt.Errorf("未知参数 %q（-- 之后只接受 --<参数名> 形式）", a)
		}
		name := strings.TrimPrefix(a, "--")
		hasVal := false
		val := ""
		if j := strings.IndexByte(name, '='); j >= 0 {
			name, val, hasVal = name[:j], name[j+1:], true
		}
		p, ok := pt[name]
		if !ok {
			return nil, fmt.Errorf("工具不支持参数 --%s", name)
		}
		if p.Type == ToolParamBoolean && !hasVal {
			out[name] = true
			continue
		}
		if !hasVal {
			if i+1 >= len(args) {
				return nil, fmt.Errorf("参数 --%s 缺少值", name)
			}
			i++
			val = args[i]
		}
		switch p.Type {
		case ToolParamString, ToolParamFile, ToolParamOutputFile, ToolParamOutputDir:
			out[name] = val
		case ToolParamStringList, ToolParamFileList:
			arr, _ := out[name].([]string)
			out[name] = append(arr, val)
		case ToolParamBoolean:
			out[name] = val == "true" || val == "1"
		case ToolParamInteger:
			n, err := strconv.ParseInt(strings.TrimSpace(val), 10, 64)
			if err != nil {
				return nil, fmt.Errorf("参数 --%s 应为整数", name)
			}
			out[name] = n
		case ToolParamNumber:
			f, err := strconv.ParseFloat(strings.TrimSpace(val), 64)
			if err != nil {
				return nil, fmt.Errorf("参数 --%s 应为数字", name)
			}
			out[name] = f
		case ToolParamJSON:
			var v any
			if err := json.Unmarshal([]byte(val), &v); err != nil {
				return nil, fmt.Errorf("参数 --%s 不是合法 JSON: %v", name, err)
			}
			out[name] = v
		default:
			return nil, fmt.Errorf("参数 --%s 类型 %s 不支持", name, p.Type)
		}
	}
	for _, name := range toolParamNames(pt) {
		p := pt[name]
		if p.Required {
			if _, ok := out[name]; !ok {
				return nil, fmt.Errorf("缺少必填参数 --%s", name)
			}
		}
		if p.Type == ToolParamFile || p.Type == ToolParamFileList || p.Type == ToolParamOutputFile || p.Type == ToolParamOutputDir {
			continue
		}
		if _, ok := out[name]; !ok && p.Default != nil {
			out[name] = p.Default
		}
	}
	return out, nil
}

func toolParamNames(pt map[string]ToolParam) []string {
	out := make([]string, 0, len(pt))
	for k := range pt {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// RenderToolHelp 从 manifest.tools[] 渲染某工具的参数手册（`tool --command <id> --help`）。
// 手册与 manifest 同源，不允许手写一份会漂移的帮助。
func RenderToolHelp(t Tool, prog string) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "用法：%s tool [标准开关] --command %s -- [参数...]\n\n%s\n\n参数：\n", prog, t.ID, t.Description)
	names := t.ParamNames()
	if len(names) == 0 {
		sb.WriteString("  （无参数）\n")
	}
	for _, n := range names {
		p := t.Params[n]
		req := ""
		if p.Required {
			req = "（必填）"
		}
		fmt.Fprintf(&sb, "  --%-16s %-12s %s%s", n, p.Type, req, p.Description)
		if p.Default != nil {
			fmt.Fprintf(&sb, "（默认 %v）", p.Default)
		}
		if len(p.Enum) > 0 {
			fmt.Fprintf(&sb, "（取值：%s）", strings.Join(p.Enum, "|"))
		}
		sb.WriteByte('\n')
	}
	return sb.String()
}
