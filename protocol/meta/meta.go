// Package meta 定义插件元数据（manifest）、能力清单与模型/资源信息结构（PLUGIN_PROTOCOL §3/§5）。
package meta

import (
	"encoding/json"
	"fmt"
	"strings"
)

// Manifest 插件元数据（控制面 initialize 上报，也用于清单/商店）。
type Manifest struct {
	ID           string       `json:"id"`
	Name         string       `json:"name"`
	Version      string       `json:"version"`
	Protocol     ProtocolRng  `json:"protocol"`
	Execution    Execution    `json:"execution"`
	Capabilities Capabilities `json:"capabilities,omitempty"`
	// DefaultChannels 声明安装后应存在的渠道实例；空表表示不自动创建。
	// initialize 返回同一份 Manifest，旧插件不带此字段仍可正常运行。
	DefaultChannels []DefaultChannel `json:"default_channels,omitempty"`
	// MultiChannels=true：允许用户自建多个渠道实例；与插件凭据添加无关。
	// 实例 ID 就是模型命名空间前缀（custom-api 这类「一个端点 = 一个前缀」的渠道；W3-44）。
	MultiChannels bool   `json:"multi_channels,omitempty"`
	Icon          string `json:"icon,omitempty"`
	Color         string `json:"color,omitempty"`
	Description   string `json:"description,omitempty"`
	// UI 声明本插件的 Web 面板入口（主面板 / 设置面板各 0～N 个 slot）。
	// 缺省（nil）表示无自定义 UI，gateway 不为其启动 serve 进程、不挂 /ext/<id>/*。
	UI *UI `json:"ui,omitempty"`
	// Tools 声明本插件提供的可选工具（供下游 agent 经 /tools/<plugin>/<tool> 调用）。
	// 空表 = 无工具。工具默认不启用（Tool.DefaultEnabled=false），由用户人审后在面板里开启。
	Tools []Tool `json:"tools,omitempty"`
	// HTTPRoutes 声明本插件 serve 进程对外暴露的通用 HTTP 路由（W3-95）。
	// gateway 按 prefix 原路径反代到插件 serve；auth 缺省 admin（走管理鉴权），
	// "none" 表示无需管理口令（仍受 hostCheck 回环约束）。
	HTTPRoutes []HTTPRoute `json:"http_routes,omitempty"`
}

// HTTPRoute 插件声明的通用 HTTP 反代路由（与 UI slot 正交）。
type HTTPRoute struct {
	Prefix string `json:"prefix"`         // 以 / 开头；不得与内建路径冲突，全局唯一
	Auth   string `json:"auth,omitempty"` // admin（缺省）| none
}

// HasServe 报告插件是否需要 gateway 按需拉起 serve 进程（声明了 UI 或 HTTP 路由）。
func (m Manifest) HasServe() bool {
	return (m.UI != nil && m.UI.HasAny()) || len(m.HTTPRoutes) > 0
}

// HasHTTPRoute 报告是否声明了指定前缀的 HTTP 路由。
func (m Manifest) HasHTTPRoute(prefix string) bool {
	for _, r := range m.HTTPRoutes {
		if r.Prefix == prefix {
			return true
		}
	}
	return false
}

// HasChannels 报告本插件是否声明渠道实例（default_channels 或 multi_channels）。
//
// 仅用于渠道实例创建/展示，不可用作凭据添加资格。插件凭据独立于渠道及池，
// 添加资格由插件 auth.methods 决定（工具插件也可持有凭据）。
func (m Manifest) HasChannels() bool {
	return len(m.DefaultChannels) > 0 || m.MultiChannels
}

// 插槽（slot）：宿主侧的插入点。插件通过**能力声明**（而非分类字段）注册到零个或多个插槽。
// 术语约定：宿主侧插入点叫「插槽/slot」，插件侧对应的声明叫「能力」——二者一一对应，
// 但视角不同（宿主决定有哪些插槽，插件决定注册哪些能力）。
//
// UI 因出现位置不同拆成两个平级插槽：主面板标签（仪表盘）与设置面板标签（配置界面）。
const (
	SlotHook      = "hook"      // 拦截器：conversation 含 hook.stream / request.prepare
	SlotModel     = "model"     // 模型服务：chat.generate / systemone.decide / images.generate（标准或准标准 API）
	SlotDashboard = "dashboard" // 仪表盘：ui.main 非空（主面板标签）
	SlotSettings  = "settings"  // 配置界面：ui.settings 非空（设置面板标签）
	SlotTool      = "tool"      // 工具：tools[] 非空
)

// Slots 返回本插件注册的插槽列表（按固定顺序：model/hook/dashboard/settings/tool）。
// 仅供展示/分组用；运行时事实仍是 capabilities 与结构化字段。
func (m Manifest) Slots() []string {
	var out []string
	if m.Capabilities.HasConversation("chat.generate") || m.Capabilities.HasControl("systemone.decide") || m.Capabilities.HasControl("images.generate") {
		out = append(out, SlotModel)
	}
	if m.Capabilities.HasConversation("hook.stream") || m.Capabilities.HasConversation("request.prepare") {
		out = append(out, SlotHook)
	}
	if m.UI != nil && len(m.UI.Main) > 0 {
		out = append(out, SlotDashboard)
	}
	if m.UI != nil && len(m.UI.Settings) > 0 {
		out = append(out, SlotSettings)
	}
	if len(m.Tools) > 0 {
		out = append(out, SlotTool)
	}
	return out
}

// UI 插件（或 core/gateway 等内建组件）向宿主注册的 Web 面板入口。
//
// 只有声明了至少一个 slot 的插件才需要实现 `serve` 命令；gateway 据此在
// 主界面/设置界面生成标签，并用 iframe 嵌入 /ext/<id>/<entry>。
// 资源必须自包含：页面内的 CSS/JS/font 一律用**相对文档路径**（../assets/x.js），
// 禁止根绝对路径（/assets/x.js）——反代会剥前缀，根绝对路径会落到宿主而非插件。
type UI struct {
	Main     []Slot `json:"main,omitempty"`     // 主面板标签（0~N）
	Settings []Slot `json:"settings,omitempty"` // 设置面板标签（0~N）
}

// HasAny 报告是否声明了任意 UI slot。
func (u *UI) HasAny() bool {
	return u != nil && (len(u.Main) > 0 || len(u.Settings) > 0)
}

// Slot 一个标签入口。ID 在同一插件的同一位置唯一；Title 是纯文本标签（非 HTML）；
// Entry 是插件 HTTP 根下的**纯相对路径**（可含子目录，如 ui/index.html），不带协议/
// 前导斜杠/反斜杠/query/片段/路径穿越段。宿主拼成 /ext/<id>/<entry>。
type Slot struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	Entry string `json:"entry"`
}

// ValidEntry 校验 entry 是否是合法相对路径：非空、无前导 "/"、无 "\\"、无 "?" "#"、
// 无协议、无 ".." 或 "." 段、无空段（a//b）。
func ValidEntry(e string) bool {
	if e == "" || strings.HasPrefix(e, "/") {
		return false
	}
	if strings.ContainsAny(e, "\\?#") || strings.Contains(e, "://") {
		return false
	}
	for _, seg := range strings.Split(e, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return false
		}
	}
	return true
}

// DefaultChannel 是插件自带的渠道实例模板。Config 仅含可公开的默认值，不含凭据。
type DefaultChannel struct {
	ID     string         `json:"id"`
	Name   string         `json:"name"`
	Config map[string]any `json:"config,omitempty"`
	// Anonymous 声明本实例**没有凭据也能工作**（匿名/免费池通道，W3-87）。
	//
	// 这是**能力事实**，不是展示偏好：它说「这个实例未登录也可调用」。
	// 装上插件、渠道实例被 core 补建出来之后即可直接使用。
	//
	// 仅描述实例无凭据可用，不决定插件能否添加凭据。
	// 模型级免费由 models.list 的 pricing 表达。
	Anonymous bool `json:"anonymous,omitempty"`

	// Free 是旧 manifest 的读取兼容字段；free:true 表示匿名实例，
	// 不表示插件不能添加凭据。新插件请使用 Anonymous。
	// Deprecated: use Anonymous.
	Free bool `json:"free,omitempty"`
}

// ProtocolRng 协议版本兼容区间。
type ProtocolRng struct {
	Min int `json:"min"`
	Max int `json:"max"`
}

// Execution 进程执行模式（PLUGIN_PROTOCOL §3.1，W3-20 定案；W3-65 收敛为单形态）。
//
// 只有 "call" 一个合法值：一个 invoke 一个进程，写完 result 即退出，无常驻。
// 字段留空视同 "call"（老插件与手写 manifest 的便利，不构成承诺）。
//
// 早期的 "stdio"（常连 JSONL RPC 循环）已按 W3-65 删除：core 从不使用它，
// 它只服务于测试/调试，而名字与 core 自身的 `ipc` 运行形态混淆。
type Execution struct {
	Control      string `json:"control"`               // 只能 "call"（留空同 call）
	Conversation string `json:"conversation"`          // 只能 "call"（留空同 call）
	MaxWorkers   int    `json:"max_workers,omitempty"` // 调用方并发上限提示（0=不限）
}

// Capabilities 按角色分组的能力集。
type Capabilities struct {
	Control      []string `json:"control,omitempty"`
	Conversation []string `json:"conversation,omitempty"`
}

// HasControl 报告是否声明某控制面能力。
func (c Capabilities) HasControl(m string) bool { return contains(c.Control, m) }

// HasConversation 报告是否声明某会话面能力。
func (c Capabilities) HasConversation(m string) bool { return contains(c.Conversation, m) }

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

// Tool 插件声明的一个可选工具（供下游 agent 经 /tools/<plugin>/<tool> 调用）。
//
// 工具是**普通 CLI 命令**：宿主/用户以
//
//	<plugin>.exe tool [ww3 标准开关] --command <tool-id> -- <参数开关...>
//
// 执行它，插件把结果以单个 JSON 对象写到 stdout（W3-96 定案，取代 W3-67 的
// “工具只是 capabilities.control 方法的别名”设计）。
//
// 参数用 ww3 专用紧凑参数表（**不是 JSON Schema**）：params 是一张
// `参数名 -> ToolParam` 的扁平映射，参数名即 CLI 开关名；required 内联在每个参数里。
// 参数类型见 ToolParam* 常量：string/integer/number/boolean/string[]/json，以及
// 文件类 file/file[]/output_file/output_dir（文件类由 agent-hook 在 HTTP 侧处理）。
// 契约：protocol/docs/PLUGIN_TOOLS.md（W3-96）。
type Tool struct {
	ID              string               `json:"id"`                         // ^[a-z][a-z0-9-]{1,40}$，插件内唯一
	Description     string               `json:"description"`                // 给人/模型看的一行描述
	Params          map[string]ToolParam `json:"params,omitempty"`           // 扁平参数表（不是 JSON Schema）
	TimeoutSeconds  int                  `json:"timeout_seconds,omitempty"`  // 0 = 用调用方默认
	EnablePolicy    string               `json:"enable_policy,omitempty"`    // required | default_on | default_off（缺省 default_off）
	AccountRequired bool                 `json:"account_required,omitempty"` // 需要账号：宿主选号并注入 --auth/--config
}

// 工具参数类型（W3-96）。
const (
	ToolParamString     = "string"
	ToolParamInteger    = "integer"
	ToolParamNumber     = "number"
	ToolParamBoolean    = "boolean"
	ToolParamStringList = "string[]"
	ToolParamJSON       = "json"
	ToolParamFile       = "file"
	ToolParamFileList   = "file[]"
	ToolParamOutputFile = "output_file"
	ToolParamOutputDir  = "output_dir"
)

// ToolParam 单个工具参数的声明（W3-96）。
type ToolParam struct {
	Type        string   `json:"type"`                  // 必填：上表的工具参数类型之一
	Required    bool     `json:"required,omitempty"`    // 必填内联在参数里（不用顶层 required 数组）
	Default     any      `json:"default,omitempty"`     // 可选默认值
	Description string   `json:"description,omitempty"` // 给人/模型看的说明
	Enum        []string `json:"enum,omitempty"`        // 可选：string/string[] 的取值枚举
}

// EffectiveEnablePolicy 返回生效的开关策略（缺省 default_off）。
func (t Tool) EffectiveEnablePolicy() string {
	if t.EnablePolicy != "" {
		return t.EnablePolicy
	}
	return ToolRequiredDefaultOff
}

const (
	ToolRequired           = "required"
	ToolRequiredDefaultOn  = "default_on"
	ToolRequiredDefaultOff = "default_off"
)

// ParamNames 返回参数名（排序，便于帮助/建参稳定）。
func (t Tool) ParamNames() []string {
	out := make([]string, 0, len(t.Params))
	for k := range t.Params {
		out = append(out, k)
	}
	sortStrings(out)
	return out
}

// OutputParams 返回声明的输出参数名：output_file（至多一个）与 output_dir（至多一个）。
func (t Tool) OutputParams() (file, dir string) {
	for _, k := range t.ParamNames() {
		switch t.Params[k].Type {
		case ToolParamOutputFile:
			if file == "" {
				file = k
			}
		case ToolParamOutputDir:
			if dir == "" {
				dir = k
			}
		}
	}
	return
}

// HasFileParams 报告是否声明了文件输入参数。
func (t Tool) HasFileParams() bool {
	for _, p := range t.Params {
		if p.Type == ToolParamFile || p.Type == ToolParamFileList {
			return true
		}
	}
	return false
}

// ValidToolID 校验工具 id：^[a-z][a-z0-9-]{1,40}$（总长 2~41）。
func ValidToolID(id string) bool {
	if len(id) < 2 || len(id) > 41 {
		return false
	}
	if id[0] < 'a' || id[0] > 'z' {
		return false
	}
	for i := 1; i < len(id); i++ {
		c := id[i]
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
			return false
		}
	}
	return true
}

// ValidParamName 校验工具参数名：^[a-z][a-z0-9_-]*$（作为 CLI 开关 --<name>；下划线保留给
// 既有字段名如 conversation_id / aspect_ratio）。
func ValidParamName(name string) bool {
	if name == "" || name[0] < 'a' || name[0] > 'z' {
		return false
	}
	for i := 1; i < len(name); i++ {
		c := name[i]
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-' || c == '_') {
			return false
		}
	}
	return true
}

func validToolParamType(t string) bool {
	switch t {
	case ToolParamString, ToolParamInteger, ToolParamNumber, ToolParamBoolean,
		ToolParamStringList, ToolParamJSON, ToolParamFile, ToolParamFileList,
		ToolParamOutputFile, ToolParamOutputDir:
		return true
	}
	return false
}

// Validate 校验单个工具的声明一致性（id / description / params / enable_policy / timeout）。
func (t Tool) Validate() error {
	if !ValidToolID(t.ID) {
		return fmt.Errorf("工具 id 非法（要求 ^[a-z][a-z0-9-]{1,40}$）: %q", t.ID)
	}
	if strings.TrimSpace(t.Description) == "" {
		return fmt.Errorf("工具 %s 缺少 description", t.ID)
	}
	switch t.EnablePolicy {
	case "", ToolRequired, ToolRequiredDefaultOn, ToolRequiredDefaultOff:
	default:
		return fmt.Errorf("工具 %s: enable_policy 非法 %q（应 required|default_on|default_off）", t.ID, t.EnablePolicy)
	}
	if t.TimeoutSeconds < 0 {
		return fmt.Errorf("工具 %s: timeout_seconds 不能为负", t.ID)
	}
	for _, name := range t.ParamNames() {
		if !ValidParamName(name) {
			return fmt.Errorf("工具 %s: 参数名 %q 非法（要求 ^[a-z][a-z0-9_-]*$）", t.ID, name)
		}
		p := t.Params[name]
		if !validToolParamType(p.Type) {
			return fmt.Errorf("工具 %s: 参数 %s 的 type 非法 %q", t.ID, name, p.Type)
		}
		if len(p.Enum) > 0 && p.Type != ToolParamString && p.Type != ToolParamStringList {
			return fmt.Errorf("工具 %s: 参数 %s 的 enum 只能用于 string/string[]", t.ID, name)
		}
		switch p.Type {
		case ToolParamOutputFile, ToolParamOutputDir:
			if p.Required {
				return fmt.Errorf("工具 %s: 输出参数 %s 由工具服务注入，不能声明 required", t.ID, name)
			}
		case ToolParamFile, ToolParamFileList:
			if p.Default != nil {
				return fmt.Errorf("工具 %s: 文件参数 %s 不能有 default", t.ID, name)
			}
		}
	}
	return t.ValidateOutputs()
}

// ValidateOutputs 校验输出参数数量（W3-96）：output_file 与 output_dir 各至多一个且互斥。
func (t Tool) ValidateOutputs() error {
	var file, dir string
	for _, k := range t.ParamNames() {
		switch t.Params[k].Type {
		case ToolParamOutputFile:
			if file != "" {
				return fmt.Errorf("工具 %s: 最多声明一个 output_file 参数（%s 与 %s 冲突）", t.ID, file, k)
			}
			file = k
		case ToolParamOutputDir:
			if dir != "" {
				return fmt.Errorf("工具 %s: 最多声明一个 output_dir 参数（%s 与 %s 冲突）", t.ID, dir, k)
			}
			dir = k
		}
	}
	if file != "" && dir != "" {
		return fmt.Errorf("工具 %s: output_file 与 output_dir 不能同时声明", t.ID)
	}
	return nil
}

// JSONSchema 把紧凑参数表转成 JSON Schema（仅供 LLM 工具注入等消费方使用）。
// 文件输入按 string（本地路径）暴露；输出参数由工具服务注入，不出现在 schema 中。
func (t Tool) JSONSchema() json.RawMessage {
	props := map[string]any{}
	var required []string
	for _, name := range t.ParamNames() {
		p := t.Params[name]
		if p.Type == ToolParamOutputFile || p.Type == ToolParamOutputDir {
			continue
		}
		obj := map[string]any{}
		switch p.Type {
		case ToolParamString, ToolParamFile:
			obj["type"] = "string"
		case ToolParamInteger:
			obj["type"] = "integer"
		case ToolParamNumber:
			obj["type"] = "number"
		case ToolParamBoolean:
			obj["type"] = "boolean"
		case ToolParamStringList:
			obj["type"] = "array"
			obj["items"] = map[string]any{"type": "string"}
		case ToolParamFileList:
			obj["type"] = "array"
			obj["items"] = map[string]any{"type": "string"}
		case ToolParamJSON:
			obj["type"] = "object"
		}
		if p.Description != "" {
			obj["description"] = p.Description
		}
		if len(p.Enum) > 0 {
			if p.Type == ToolParamStringList {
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
		sortStrings(required)
		root["required"] = required
	}
	b, _ := json.Marshal(root)
	return b
}

// ModelInfo 模型信息（models.list，PLUGIN_PROTOCOL §5.2）。允许 null 的字段用指针/零值区分。
type ModelInfo struct {
	ID           string        `json:"id"`
	Name         string        `json:"name,omitempty"`
	Context      *int          `json:"context,omitempty"`
	InputPrice   *float64      `json:"input_price,omitempty"`
	OutputPrice  *float64      `json:"output_price,omitempty"`
	Capabilities Capabilities2 `json:"capabilities,omitempty"`
	// MaxTokens 上游声明的**单次响应输出上限**（tokens）；nil = 未声明，消费方不得编造。
	// 与 Context（输入上下文）不是一个概念：OpenRouter 称 max_completion_tokens，
	// OpenAI 官方 /models 根本不返回，故多数渠道为 nil。下游用于 /v1/models 的
	// max_output_tokens 字段（缺该字段时客户端只按自己的默认值截断）。
	MaxTokens *int `json:"max_tokens,omitempty"`

	// 思考档位（W3-32，迁移旧版 provider.ModelInfo 的 issue #96 能力）。
	//
	// Efforts 是上游目录**显式声明**的可选档位枚举（wire 值原样，如
	// ["none","low","medium","high","xhigh"]）。nil = 上游未声明 → 消费方
	// **不得自行编造**（与 Context 的「未知不声明」哲学一致）。
	// 空切片与 nil 语义相同（上游给了空表等同没声明）。
	//
	// 跨渠道唯一通用值只有 "off"（关思考）；其余枚举由渠道自定，见 CleanEfforts。
	Efforts []string `json:"efforts,omitempty"`
	// DefaultEffort 上游声明的默认档位；必须落在 Efforts 内，否则视为未声明（空）。
	DefaultEffort string `json:"default_effort,omitempty"`
	// CanDisableThinking 该模型思考能否真正关闭。三态：nil = 上游未声明；
	// false = **假关**（关掉照样思考照样计费，gemini-ext 实测 195 token）或不可关；
	// true = 确认可关。消费方据此把 "off" 解释成「请求了但可能无效」。
	CanDisableThinking *bool `json:"can_disable_thinking,omitempty"`

	// Pricing 模型倍率（W3-60 二轮对齐旧版费率页；随 models.list 目录一并上报）。
	// nil = 上游目录无计价信息 → 面板显 unknown，绝不臆造。详见 Pricing。
	Pricing *Pricing `json:"pricing,omitempty"`
}

// Pricing 模型倍率（旧版 dev provider.ModelPricing 的 ww3 形态，随目录逐模型上报）。
// 语义与旧版一致：Rate 是**相对计价倍数**（多为「每次请求消耗的积分/倍率」，如
// workbuddy 目录的 credits、lobsterai 的 multiplier），**不是 ¥/k 绝对单价**——
// 那类字段是 InputPrice/OutputPrice（多数渠道上游根本不提供，保持 nil）。
//
// Explicit 沿用旧版 ModelPricing 的口径：上游目录**缺倍率字段**（如 workbuddy 的
// auto 类模型根本没有 credits）时置 false，此时 Rate 无意义，消费方必须显 unknown、
// 不得当「免费」；nil/true = 来自上游显式字段（零值兼容：老实现未设视为 true）。
type Pricing struct {
	Rate     float64 `json:"rate"`               // 倍率值；Explicit=false 时无意义
	Note     string  `json:"note,omitempty"`     // 促销/标签文案（如「限时免费」，上游 badge 去色后的文本）
	Color    string  `json:"color,omitempty"`    // 上游 badge 附带颜色（形如 "#FF0000"），无则空
	Explicit *bool   `json:"explicit,omitempty"` // nil/true = 显式倍率；false = 缺字段，Rate 不可采信
}

// Priced 报告该倍率是否可采信（Explicit 为 nil 或 true）。
func (p *Pricing) Priced() bool { return p != nil && (p.Explicit == nil || *p.Explicit) }

// Free 报告上游是否明确标注免费（显式倍率且为 0）。
func (p *Pricing) Free() bool { return p.Priced() && p.Rate == 0 }

// CleanEfforts 规范化上游声明档位表：去空白、去重保序、丢空串；
// 全部无效时返回 nil（「上游没给合法列表就不编档」）。
// 与旧版 dev provider.CleanEfforts 同口径。
func CleanEfforts(raw []string) []string {
	out := make([]string, 0, len(raw))
	seen := make(map[string]bool, len(raw))
	for _, s := range raw {
		if s = strings.TrimSpace(s); s == "" || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// Capabilities2 模型能力标记（勿臆造：未探测就不置 true）。
type Capabilities2 struct {
	Tools     bool `json:"tools,omitempty"`
	Vision    bool `json:"vision,omitempty"`
	Reasoning bool `json:"reasoning,omitempty"`
}

// ResourceItem 额度/积分项（旧版 provider.ResourceItem 语义，IPC_CHAT §5 / AGENTS §7.3）。
type ResourceItem struct {
	Name     string   `json:"name"`
	Total    *float64 `json:"total,omitempty"`
	Used     *float64 `json:"used,omitempty"`
	Remain   *float64 `json:"remain,omitempty"`
	Unit     string   `json:"unit,omitempty"` // 空=credits；"token"
	Usable   bool     `json:"usable,omitempty"`
	InfoOnly bool     `json:"info_only,omitempty"`
	Key      string   `json:"key,omitempty"`       // 稳定 ID 供 stat 差分对账
	ExpireAt string   `json:"expire_at,omitempty"` // YYYY-MM-DD 墙钟日 或 RFC3339；空=未下发
}

// AccountInfo 账号视图（accounts.list）。
// Prefixes 是该账号可服务的模型命名空间前缀（workbuddy 系一插件双前缀 workbuddy/workbuddyai），
// core 据此在模型解析时把 `workbuddyai/gpt-5.5` 路由到正确的渠道/账号。
type AccountInfo struct {
	UID       string   `json:"uid"`
	Nickname  string   `json:"nickname,omitempty"`
	Status    string   `json:"status,omitempty"` // ok | cooling | disabled | session_dead
	LoginKind string   `json:"login_kind,omitempty"`
	ExpiresAt string   `json:"expires_at,omitempty"`
	ChannelID string   `json:"channel_id,omitempty"`
	Region    string   `json:"region,omitempty"`
	Credits   *float64 `json:"credits,omitempty"`
	Unit      string   `json:"unit,omitempty"`
	Prefixes  []string `json:"prefixes,omitempty"`
	// AuthFile 是凭据标识（<data>/auths/<auth_file>.json，无后缀）。
	// 它是账号在主程序与插件之间的唯一稳定标示（UID 可能跨区重名，见 PLUGIN_CLI §5.2）。
	AuthFile string `json:"auth_file,omitempty"`
}

// sortStrings 小规模插入排序（避免为一个辅助函数引入排序依赖差异）。
func sortStrings(a []string) {
	for i := 1; i < len(a); i++ {
		for j := i; j > 0 && a[j] < a[j-1]; j-- {
			a[j], a[j-1] = a[j-1], a[j]
		}
	}
}
