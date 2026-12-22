package tools

// 工具参数表（W3-96）：manifest.tools[].params 是紧凑参数表（参数名 -> {type,required?,default?,
// description?,enum?}）。本文件负责三件事：
//   1. 把 HTTP 请求参数（JSON 或 multipart）按参数表校验并规范成 map；
//   2. 把规范化参数转成插件 CLI 的 `tool ... --command <id> -- <args...>` 参数数组；
//   3. 生成工具详情里的 few-shot（JSON / multipart curl）与 LLM 可见的 JSON Schema。

import (
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"

	"wild-work3/main/protocol/meta"
)

// clampOptionalDefault 为可选标量参数补上 manifest 声明的 default，使插件 CLI 在 `--`
// 之后能可靠收到该值（CLI 端没有 JSON Schema 的 default 语义，缺省只能由调用方补，
// W3-96：`default` 是「调用方未给时的值」）。文件类/输出类参数不补。
func clampOptionalDefault(pt ParamTable, vals map[string]any) {
	for name, p := range pt {
		if p.Default == nil || p.Required {
			continue
		}
		if _, ok := vals[name]; ok {
			continue
		}
		switch p.Type {
		case meta.ToolParamOutputFile, meta.ToolParamOutputDir, meta.ToolParamFile, meta.ToolParamFileList:
			continue
		}
		vals[name] = p.Default
	}
}

// ReadFileParamsFromJSON 在 JSON 请求里拒绝文件类参数（必须 multipart 上传）。
func RejectFileParamsInJSON(toolID string, pt ParamTable, raw map[string]any) error {
	for name := range raw {
		p, ok := pt[name]
		if ok && (p.Type == meta.ToolParamFile || p.Type == meta.ToolParamFileList) {
			return fmt.Errorf("文件参数 %s 必须用 multipart 上传（不能直接传服务器本地路径）", name)
		}
	}
	return nil
}

var _ = os.Stat

// ParamTable 是某个工具的紧凑参数表（参数名 -> 声明）。
type ParamTable map[string]meta.ToolParam

// InputFileParams 返回文件输入参数名（file 与 file[]，排序稳定）。
func (pt ParamTable) InputFileParams() (single, multi []string) {
	for _, k := range pt.sorted() {
		switch pt[k].Type {
		case meta.ToolParamFile:
			single = append(single, k)
		case meta.ToolParamFileList:
			multi = append(multi, k)
		}
	}
	return
}

// OutputParams 返回输出参数名（至多一个 output_file、一个 output_dir，互斥）。
func (pt ParamTable) OutputParams() (file, dir string) {
	for _, k := range pt.sorted() {
		switch pt[k].Type {
		case meta.ToolParamOutputFile:
			if file == "" {
				file = k
			}
		case meta.ToolParamOutputDir:
			if dir == "" {
				dir = k
			}
		}
	}
	return
}

func (pt ParamTable) sorted() []string {
	out := make([]string, 0, len(pt))
	for k := range pt {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// ValidateParams 校验调用方参数（JSON 或 multipart）是否满足参数表，返回规范化后的值：
//   - 未知参数 → 错误；
//   - 类型不符 → 错误；
//   - 必填缺失 → 错误；
//   - file / file[] 的值必须是「已上传落盘的路径」（由调用方在 multipart 阶段填成 map 或 []string）；
//   - output_file / output_dir 由调用方（服务端）注入，不接受调用方传值（此处忽略/拒绝）。
//
// files 是本次 multipart 上传落盘后的「参数名 -> []路径」（JSON 请求时为空）。
func ValidateParams(toolID string, pt ParamTable, raw map[string]any, files map[string][]string) (map[string]any, error) {
	out := map[string]any{}
	for k, v := range raw {
		if _, ok := pt[k]; !ok {
			return nil, fmt.Errorf("工具 %s 不支持参数 %q", toolID, k)
		}
		out[k] = v
	}
	for _, name := range pt.sorted() {
		p := pt[name]
		switch p.Type {
		case meta.ToolParamOutputFile, meta.ToolParamOutputDir:
			// 服务端注入；调用方传了也不采用。
			delete(out, name)
		case meta.ToolParamFile:
			if len(files[name]) == 0 {
				if p.Required {
					return nil, fmt.Errorf("缺少必填文件参数 %s（请用 multipart 上传）", name)
				}
				delete(out, name)
				continue
			}
			if len(files[name]) > 1 {
				return nil, fmt.Errorf("文件参数 %s 只能上传一个文件", name)
			}
			out[name] = files[name][0]
		case meta.ToolParamFileList:
			if len(files[name]) == 0 {
				if p.Required {
					return nil, fmt.Errorf("缺少必填文件参数 %s（请用 multipart 上传）", name)
				}
				delete(out, name)
				continue
			}
			arr := make([]any, 0, len(files[name]))
			for _, f := range files[name] {
				arr = append(arr, f)
			}
			out[name] = arr
		default:
			v, ok := out[name]
			if !ok || v == nil {
				if p.Required {
					return nil, fmt.Errorf("缺少必填参数 %s", name)
				}
				delete(out, name)
				continue
			}
			nv, err := coerceParam(name, p, v)
			if err != nil {
				return nil, err
			}
			out[name] = nv
		}
	}
	// multipart 上传了但参数表里没有的文件字段（或类型不对）→ 报错，不静默丢弃。
	for field := range files {
		p, ok := pt[field]
		if !ok || (p.Type != meta.ToolParamFile && p.Type != meta.ToolParamFileList) {
			return nil, fmt.Errorf("附件字段 %q 不对应任何文件参数", field)
		}
	}
	return out, nil
}

// coerceParam 按参数类型转换/校验单个值。
func coerceParam(name string, p meta.ToolParam, v any) (any, error) {
	switch p.Type {
	case meta.ToolParamString:
		s, ok := v.(string)
		if !ok {
			return nil, fmt.Errorf("参数 %s 应为字符串", name)
		}
		return s, nil
	case meta.ToolParamInteger:
		switch x := v.(type) {
		case float64:
			if x != float64(int64(x)) {
				return nil, fmt.Errorf("参数 %s 应为整数", name)
			}
			return int64(x), nil
		case int64:
			return x, nil
		case int:
			return int64(x), nil
		case json.Number:
			n, err := x.Int64()
			if err != nil {
				return nil, fmt.Errorf("参数 %s 应为整数", name)
			}
			return n, nil
		case string:
			n, err := strconv.ParseInt(strings.TrimSpace(x), 10, 64)
			if err != nil {
				return nil, fmt.Errorf("参数 %s 应为整数", name)
			}
			return n, nil
		}
		return nil, fmt.Errorf("参数 %s 应为整数", name)
	case meta.ToolParamNumber:
		switch x := v.(type) {
		case float64:
			return x, nil
		case int64:
			return float64(x), nil
		case int:
			return float64(x), nil
		case json.Number:
			f, err := x.Float64()
			if err != nil {
				return nil, fmt.Errorf("参数 %s 应为数字", name)
			}
			return f, nil
		case string:
			f, err := strconv.ParseFloat(strings.TrimSpace(x), 64)
			if err != nil {
				return nil, fmt.Errorf("参数 %s 应为数字", name)
			}
			return f, nil
		}
		return nil, fmt.Errorf("参数 %s 应为数字", name)
	case meta.ToolParamBoolean:
		switch x := v.(type) {
		case bool:
			return x, nil
		case string:
			b, err := strconv.ParseBool(strings.TrimSpace(x))
			if err != nil {
				return nil, fmt.Errorf("参数 %s 应为布尔值", name)
			}
			return b, nil
		}
		return nil, fmt.Errorf("参数 %s 应为布尔值", name)
	case meta.ToolParamStringList:
		switch x := v.(type) {
		case []string:
			return x, nil
		case []any:
			out := make([]string, 0, len(x))
			for _, it := range x {
				s, ok := it.(string)
				if !ok {
					return nil, fmt.Errorf("参数 %s 应为字符串数组", name)
				}
				out = append(out, s)
			}
			return out, nil
		case string:
			// CLI 可重复 — 在 JSON 里给单个字符串也接受为单元素数组。
			return []string{x}, nil
		}
		return nil, fmt.Errorf("参数 %s 应为字符串数组", name)
	case meta.ToolParamJSON:
		// 任意 JSON 值：数组/对象原样保留（转成字符串时用 JSON 文本）。
		return v, nil
	}
	return nil, fmt.Errorf("参数 %s 类型 %s 不支持", name, p.Type)
}

// BuildArgs 把规范化参数转成插件 CLI `--` 之后的参数数组（W3-96）。
// 顺序按参数名排序，保证可复现；同名数组参数重复出现、保序、不切逗号。
func BuildArgs(pt ParamTable, vals map[string]any) ([]string, error) {
	var args []string
	for _, name := range pt.sorted() {
		p := pt[name]
		v, ok := vals[name]
		if !ok || v == nil {
			continue
		}
		flag := "--" + name
		switch p.Type {
		case meta.ToolParamBoolean:
			b, _ := v.(bool)
			if b {
				args = append(args, flag)
			} else {
				args = append(args, flag+"=false")
			}
		case meta.ToolParamStringList:
			list, _ := v.([]string)
			for _, s := range list {
				args = append(args, flag, s)
			}
		case meta.ToolParamString, meta.ToolParamFile, meta.ToolParamOutputFile, meta.ToolParamOutputDir:
			s, _ := v.(string)
			args = append(args, flag, s)
		case meta.ToolParamFileList:
			switch x := v.(type) {
			case []string:
				for _, s := range x {
					args = append(args, flag, s)
				}
			case []any:
				for _, it := range x {
					if s, ok := it.(string); ok {
						args = append(args, flag, s)
					}
				}
			}
		case meta.ToolParamInteger:
			args = append(args, flag, strconv.FormatInt(toInt64(v), 10))
		case meta.ToolParamNumber:
			args = append(args, flag, strconv.FormatFloat(toFloat(v), 'g', -1, 64))
		case meta.ToolParamJSON:
			b, err := json.Marshal(v)
			if err != nil {
				return nil, err
			}
			args = append(args, flag, string(b))
		default:
			return nil, fmt.Errorf("参数 %s 类型 %s 不支持", name, p.Type)
		}
	}
	return args, nil
}

func toInt64(v any) int64 {
	switch x := v.(type) {
	case int64:
		return x
	case int:
		return int64(x)
	case float64:
		return int64(x)
	}
	return 0
}

func toFloat(v any) float64 {
	switch x := v.(type) {
	case float64:
		return x
	case int64:
		return float64(x)
	case int:
		return float64(x)
	}
	return 0
}

// LLMSchema 把参数表转成 LLM 可见的 JSON Schema（文件输入按 string 本地路径；输出参数不出现）。
// 语义与 meta.Tool.JSONSchema 一致，这里用 map 形式便于拼装。
func LLMSchema(pt ParamTable) json.RawMessage {
	props := map[string]any{}
	var required []string
	for _, name := range pt.sorted() {
		p := pt[name]
		if p.Type == meta.ToolParamOutputFile || p.Type == meta.ToolParamOutputDir {
			continue
		}
		obj := map[string]any{}
		switch p.Type {
		case meta.ToolParamString, meta.ToolParamFile:
			obj["type"] = "string"
		case meta.ToolParamInteger:
			obj["type"] = "integer"
		case meta.ToolParamNumber:
			obj["type"] = "number"
		case meta.ToolParamBoolean:
			obj["type"] = "boolean"
		case meta.ToolParamStringList, meta.ToolParamFileList:
			obj["type"] = "array"
			obj["items"] = map[string]any{"type": "string"}
		case meta.ToolParamJSON:
			obj["type"] = "object"
		}
		if p.Description != "" {
			obj["description"] = p.Description
		}
		if len(p.Enum) > 0 {
			if p.Type == meta.ToolParamStringList {
				obj["items"].(map[string]any)["enum"] = p.Enum
			} else {
				obj["enum"] = p.Enum
			}
		}
		if p.Default != nil {
			obj["default"] = p.Default
		}
		props[name] = obj
		if p.Required {
			required = append(required, name)
		}
	}
	root := map[string]any{"type": "object", "properties": props}
	if len(required) > 0 {
		sort.Strings(required)
		root["required"] = required
	}
	b, _ := json.Marshal(root)
	return b
}

// ExampleParams 生成一个最小可调用示例（只填必填；文件参数用占位文件名）。
func ExampleParams(pt ParamTable) map[string]any {
	out := map[string]any{}
	for _, name := range pt.sorted() {
		p := pt[name]
		if p.Type == meta.ToolParamOutputFile || p.Type == meta.ToolParamOutputDir || !p.Required {
			continue
		}
		switch p.Type {
		case meta.ToolParamInteger:
			if n, ok := p.Default.(float64); ok {
				out[name] = n
			} else {
				out[name] = 1
			}
		case meta.ToolParamNumber:
			out[name] = 1
		case meta.ToolParamBoolean:
			out[name] = true
		case meta.ToolParamStringList:
			if len(p.Enum) > 0 {
				out[name] = []string{p.Enum[0]}
			} else {
				out[name] = []string{"<" + name + ">"}
			}
		case meta.ToolParamFileList:
			out[name] = []string{"<本地文件路径>"}
		case meta.ToolParamJSON:
			out[name] = map[string]any{}
		case meta.ToolParamString:
			if len(p.Enum) > 0 {
				out[name] = p.Enum[0]
			} else {
				out[name] = "<" + name + ">"
			}
		case meta.ToolParamFile:
			out[name] = "<本地文件路径>"
		}
	}
	return out
}
