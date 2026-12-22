package tools

// HTTP 面（W3-96）：/tools/*（agent-facing）、/tool_downloads/*（无鉴权下载）、
// /api/tools*（管理面，经 /ext/agent/api/... 由 gateway 反代，走 admin 鉴权）。
//
// 工具是普通 CLI（args → stdout 单个 JSON；W3-96）：本文件负责把 HTTP 请求按 manifest
// 参数表校验、把 multipart 上传落盘、生成输出路径、转换成 CLI 参数数组，然后调用
// core 的 /internal/tool-exec 由 core spawn 插件 CLI；再校验输出清单并包装响应。

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"wild-work3/main/protocol/meta"
)

// maxBody 工具 API 请求体上限（40MiB）。
const maxBody = 40 << 20

// coreManifest 是 core /internal/plugins 返回的条目。
type coreManifest struct {
	PluginID string        `json:"plugin_id"`
	Manifest meta.Manifest `json:"manifest"`
}

// Server 工具总线 HTTP 服务（挂在 agent-hook 的 serve 进程里）。
type Server struct {
	Store   *Store
	CoreURL string // http://127.0.0.1:<core port>（WW3_CORE_URL）
	Logf    func(format string, a ...any)
}

func (s *Server) logf(format string, a ...any) {
	if s.Logf != nil {
		s.Logf(format, a...)
	}
}

// Routes 注册路由（mux 根）。
func (s *Server) Routes(mux *http.ServeMux) {
	mux.HandleFunc("/tools", s.handleTools)
	mux.HandleFunc("/tools/", s.handleTools)
	mux.HandleFunc("/tool_downloads/", s.handleDownload)
	mux.HandleFunc("/api/tools", s.handleAdminTools)
	mux.HandleFunc("/api/tools/config", s.handleAdminConfig)
	mux.HandleFunc("/api/tools/log", s.handleAdminLog)
	mux.HandleFunc("/api/tools/storage", s.handleAdminStorage)
	mux.HandleFunc("/api/tools/storage/clean", s.handleAdminStorageClean)
}

// ---- core 内部回环 API ----

func (s *Server) coreDo(method, path string, body io.Reader, contentType string) (*http.Response, error) {
	if s.CoreURL == "" {
		return nil, fmt.Errorf("core 地址未配置（WW3_CORE_URL 为空）")
	}
	req, err := http.NewRequest(method, strings.TrimRight(s.CoreURL, "/")+path, body)
	if err != nil {
		return nil, err
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	return http.DefaultClient.Do(req)
}

// manifests 拉取全部插件 manifest（带 5s 超时）。
func (s *Server) manifests() ([]coreManifest, error) {
	resp, err := s.coreDo(http.MethodGet, "/internal/plugins", nil, "")
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("core /internal/plugins 回 %d", resp.StatusCode)
	}
	var out []coreManifest
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, err
	}
	return out, nil
}

// toolExec 调 core /internal/tool-exec：按 W3-96 以普通 CLI 方式执行插件工具。
func (s *Server) toolExec(pluginID, toolID string, args []string, channelID string, accountRequired bool, timeoutSec int) (*execResult, int, error) {
	b, _ := json.Marshal(map[string]any{
		"plugin_id": pluginID, "tool_id": toolID, "args": args,
		"channel_id": channelID, "account_required": accountRequired, "timeout_seconds": timeoutSec,
	})
	resp, err := s.coreDo(http.MethodPost, "/internal/tool-exec", strings.NewReader(string(b)), "application/json")
	if err != nil {
		return nil, http.StatusBadGateway, err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if resp.StatusCode != 200 {
		var e struct {
			Error string `json:"error"`
			Kind  string `json:"kind"`
		}
		_ = json.Unmarshal(raw, &e)
		if e.Error == "" {
			e.Error = string(raw)
		}
		return nil, resp.StatusCode, &invokeError{code: resp.StatusCode, kind: e.Kind, msg: e.Error}
	}
	var r execResult
	if err := json.Unmarshal(raw, &r); err != nil {
		return nil, http.StatusBadGateway, fmt.Errorf("core /internal/tool-exec 回包解析失败: %v", err)
	}
	return &r, 200, nil
}

// execResult 是 core /internal/tool-exec 的返回。
type execResult struct {
	ExitCode int    `json:"exit_code"`
	Stdout   string `json:"stdout"`
	Stderr   string `json:"stderr"`
	TimedOut bool   `json:"timed_out"`
	Duration int64  `json:"duration_ms"`
}

type invokeError struct {
	code int
	kind string
	msg  string
}

func (e *invokeError) Error() string { return e.msg }

// ---- 工具目录与开关 ----

// ToolView 列表项 / 详情。
type ToolView struct {
	PluginID        string                    `json:"plugin_id"`
	ToolID          string                    `json:"tool_id"`
	Description     string                    `json:"description"`
	Params          map[string]meta.ToolParam `json:"params,omitempty"`
	TimeoutSeconds  int                       `json:"timeout_seconds,omitempty"`
	EnablePolicy    string                    `json:"enable_policy"`
	Enabled         bool                      `json:"enabled"`
	AccountRequired bool                      `json:"account_required,omitempty"`
	FileInputs      []string                  `json:"file_inputs,omitempty"`
	FileOutputs     []string                  `json:"file_outputs,omitempty"`
	Invoke          *InvokeInfo               `json:"invoke,omitempty"`
}

// InvokeInfo 调用说明（详情接口返回；包含自动生成的 few-shot）。
type InvokeInfo struct {
	Method      string          `json:"method"`
	Path        string          `json:"path"`
	ContentType string          `json:"content_type"`
	Body        json.RawMessage `json:"body,omitempty"`
	Examples    []CallExample   `json:"examples,omitempty"`
	OutputFiles string          `json:"output_files,omitempty"`
	CLI         string          `json:"cli,omitempty"`
}

// CallExample 一条自动生成的调用示例（JSON 或 multipart curl）。
type CallExample struct {
	Kind        string `json:"kind"` // json | multipart
	Curl        string `json:"curl"`
	ContentType string `json:"content_type,omitempty"`
	Note        string `json:"note,omitempty"`
}

// allTools 聚合全部插件工具 + 有效开关（按 plugin/tool 字典序）。
func (s *Server) allTools() ([]ToolView, error) {
	ms, err := s.manifests()
	if err != nil {
		return nil, err
	}
	sw := s.Store.Switches()
	out := make([]ToolView, 0)
	for _, it := range ms {
		for _, t := range it.Manifest.Tools {
			tv := toolView(it.PluginID, t, sw)
			out = append(out, tv)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].PluginID != out[j].PluginID {
			return out[i].PluginID < out[j].PluginID
		}
		return out[i].ToolID < out[j].ToolID
	})
	return out, nil
}

// toolView 由 manifest 里的工具声明构造视图（含是否启用与文件参数摘要）。
func toolView(pluginID string, t meta.Tool, sw map[string]bool) ToolView {
	policy := t.EffectiveEnablePolicy()
	on := policy != meta.ToolRequiredDefaultOff
	if v, ok := sw[pluginID+"/"+t.ID]; ok && policy != meta.ToolRequired {
		on = v
	}
	pt := ParamTable(t.Params)
	ti := &ToolView{
		PluginID: pluginID, ToolID: t.ID, Description: t.Description,
		Params: t.Params, TimeoutSeconds: t.TimeoutSeconds,
		EnablePolicy: policy, Enabled: on, AccountRequired: t.AccountRequired,
	}
	if single, multi := pt.InputFileParams(); len(single) > 0 || len(multi) > 0 {
		ti.FileInputs = append(append([]string{}, single...), multi...)
		sort.Strings(ti.FileInputs)
	}
	if f, d := pt.OutputParams(); f != "" || d != "" {
		if f != "" {
			ti.FileOutputs = append(ti.FileOutputs, f)
		}
		if d != "" {
			ti.FileOutputs = append(ti.FileOutputs, d)
		}
	}
	ti.Invoke = buildInvokeInfo(pluginID, t, pt)
	return *ti
}

// findTool 按 plugin/tool 定位工具声明与有效开关。
func (s *Server) findTool(pluginID, toolID string) (*ToolView, *meta.Tool, error) {
	ms, err := s.manifests()
	if err != nil {
		return nil, nil, err
	}
	sw := s.Store.Switches()
	for _, it := range ms {
		if it.PluginID != pluginID {
			continue
		}
		for i := range it.Manifest.Tools {
			t := &it.Manifest.Tools[i]
			if t.ID != toolID {
				continue
			}
			tv := toolView(pluginID, *t, sw)
			return &tv, t, nil
		}
	}
	return nil, nil, nil
}

// buildInvokeInfo 生成工具详情里的调用说明与 few-shot（W3-96）。
//   - 无文件输入：JSON POST 示例（params 直接作为 JSON body 的 params 字段）；
//   - 有 file / file[]：multipart 示例（固定 JSON 字段 params + 文件字段名=参数名）；
//   - 有 output_file / output_dir：说明里注明响应含 output_files 下载清单。
//
// 插件只需声明文件参数能力，不必知道 HTTP multipart 细节。
func buildInvokeInfo(pluginID string, t meta.Tool, pt ParamTable) *InvokeInfo {
	path := "/tools/" + pluginID + "/" + t.ID
	ex := ExampleParams(pt)
	paramsJSON, _ := json.Marshal(ex)
	info := &InvokeInfo{Method: http.MethodPost, Path: path}
	single, multi := pt.InputFileParams()
	hasFile := len(single) > 0 || len(multi) > 0
	outFile, outDir := pt.OutputParams()
	cliArgs := ""
	if b, err := BuildArgs(pt, ex); err == nil && len(b) > 0 {
		cliArgs = " -- " + shellJoin(b)
	}
	info.CLI = "<plugin> tool --command " + t.ID + cliArgs
	switch {
	case hasFile:
		info.ContentType = "multipart/form-data"
		var sb strings.Builder
		sb.WriteString("curl -sS -X POST \"<gateway>" + path + "\"")
		sb.WriteString("\n  -F 'params=" + string(paramsJSON) + "'")
		for _, name := range single {
			if p := pt[name]; p.Required {
				sb.WriteString("\n  -F '" + name + "=@<本地文件路径>'")
			} else {
				sb.WriteString("\n  [-F '" + name + "=@<本地文件路径>']")
			}
		}
		for _, name := range multi {
			sb.WriteString("\n  -F '" + name + "=@<本地文件路径>'")
		}
		note := "文件参数用 multipart 上传（字段名=参数名；file[] 可重复同名字段）；不要传服务器本地路径。"
		if outFile != "" || outDir != "" {
			note += " 响应含 output_files 下载清单（相对输出目录的路径数组），下载地址在 output_files[].url。"
		}
		info.Examples = append(info.Examples, CallExample{Kind: "multipart", Curl: sb.String(), ContentType: "multipart/form-data", Note: note})
	default:
		info.ContentType = "application/json"
		body := map[string]any{"params": ex}
		b, _ := json.Marshal(body)
		info.Body = b
		curl := "curl -sS -X POST \"<gateway>" + path + "\" \\\n  -H \"Content-Type: application/json\" \\\n  -d '" + string(b) + "'"
		note := "JSON 请求：body 为 {\"params\": {...}}（可带 channel_id）。"
		if outFile != "" || outDir != "" {
			note += " 响应含 output_files 下载清单。"
		}
		info.Examples = append(info.Examples, CallExample{Kind: "json", Curl: curl, ContentType: "application/json", Note: note})
	}
	if outFile != "" || outDir != "" {
		info.OutputFiles = "stdout JSON 必须包含 output_files: [相对输出目录的路径...]；agent-hook 校验后转为 {path,url,size} 下载清单"
	}
	return info
}

// shellJoin 仅用于展示示例里的 CLI 片段（不是实际执行路径）。
func shellJoin(args []string) string {
	out := make([]string, 0, len(args))
	for _, a := range args {
		if strings.ContainsAny(a, " \t\"'") {
			out = append(out, strconv.Quote(a))
		} else {
			out = append(out, a)
		}
	}
	return strings.Join(out, " ")
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, code int, msg string) {
	writeErrCode(w, code, "", msg)
}

func writeErrCode(w http.ResponseWriter, code int, kind, msg string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	m := map[string]any{"ok": false, "error": msg}
	if kind != "" {
		m["code"] = kind
	}
	_ = json.NewEncoder(w).Encode(m)
}

// handleTools 分发 /tools*。
func (s *Server) handleTools(w http.ResponseWriter, r *http.Request) {
	rest := strings.Trim(strings.TrimPrefix(r.URL.Path, "/tools"), "/")
	var segs []string
	if rest != "" {
		segs = strings.Split(rest, "/")
	}
	switch len(segs) {
	case 0:
		if r.Method != http.MethodGet {
			writeErr(w, 405, "方法不允许")
			return
		}
		list, err := s.allTools()
		if err != nil {
			writeErr(w, 502, err.Error())
			return
		}
		enabled := make([]ToolView, 0, len(list))
		for _, t := range list {
			if t.Enabled {
				enabled = append(enabled, t)
			}
		}
		writeJSON(w, enabled)
	case 1:
		if r.Method != http.MethodGet {
			writeErr(w, 405, "方法不允许")
			return
		}
		list, err := s.allTools()
		if err != nil {
			writeErr(w, 502, err.Error())
			return
		}
		out := make([]ToolView, 0)
		found := false
		for _, t := range list {
			if t.PluginID == segs[0] {
				found = true
				if t.Enabled {
					out = append(out, t)
				}
			}
		}
		if !found {
			writeErr(w, 404, "插件未声明工具: "+segs[0])
			return
		}
		writeJSON(w, map[string]any{"plugin_id": segs[0], "tools": out})
	case 2:
		s.handleTool(w, r, segs[0], segs[1])
	default:
		writeErr(w, 404, "路径应为 /tools、/tools/<plugin_id> 或 /tools/<plugin_id>/<tool_id>")
	}
}

// handleTool GET 详情 / POST 执行。
func (s *Server) handleTool(w http.ResponseWriter, r *http.Request, pluginID, toolID string) {
	tv, _, err := s.findTool(pluginID, toolID)
	if err != nil {
		writeErr(w, 502, err.Error())
		return
	}
	if tv == nil {
		writeErr(w, 404, fmt.Sprintf("工具未找到: %s/%s", pluginID, toolID))
		return
	}
	switch r.Method {
	case http.MethodGet:
		if !tv.Enabled {
			writeErr(w, 404, "工具未找到或未启用: "+pluginID+"/"+toolID)
			return
		}
		writeJSON(w, tv)
	case http.MethodPost:
		s.invokeTool(w, r, tv)
	default:
		writeErr(w, 405, "方法不允许")
	}
}

// invokeTool 执行一次工具调用：校验 → 文件处理 → 转 CLI 参数 → core spawn → 校验输出。
func (s *Server) invokeTool(w http.ResponseWriter, r *http.Request, tv *ToolView) {
	start := time.Now()
	rec := Record{PluginID: tv.PluginID, ToolID: tv.ToolID, Command: tv.ToolID, Source: "http"}
	fail := func(code int, kind, msg string, clean bool, invID string) {
		rec.OK = false
		rec.Code = kind
		rec.ErrKind = kind
		rec.Message = msg
		rec.TimeMs = time.Since(start).Milliseconds()
		s.Store.AppendRecord(rec)
		if clean && invID != "" {
			s.cleanInvocation(invID)
		}
		writeErrCode(w, code, kind, msg)
	}
	if !tv.Enabled {
		fail(http.StatusForbidden, "not_supported", fmt.Sprintf("工具未启用: %s/%s（请在面板里开启）", tv.PluginID, tv.ToolID), false, "")
		return
	}
	_, mt, err := s.findTool(tv.PluginID, tv.ToolID)
	if err != nil || mt == nil {
		writeErr(w, 404, "工具未找到")
		return
	}
	pt := ParamTable(mt.Params)
	invID := NewInvocationID()

	// 1) 解析请求：application/json（body {params, channel_id}）或 multipart（字段 params + 文件参数）。
	var rawParams map[string]any
	var channelID string
	files := map[string][]string{}
	isMultipart := strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/")
	if isMultipart {
		var ferr error
		rawParams, channelID, files, ferr = s.parseMultipart(w, r, invID, pt)
		if ferr != nil {
			s.cleanInvocation(invID)
			writeErr(w, 400, ferr.Error())
			return
		}
	} else {
		r.Body = http.MaxBytesReader(w, r.Body, maxBody)
		var body struct {
			Params    json.RawMessage `json:"params"`
			ChannelID string          `json:"channel_id"`
		}
		if derr := json.NewDecoder(r.Body).Decode(&body); derr != nil && derr != io.EOF {
			fail(400, "bad_params", "请求体不是合法 JSON: "+derr.Error(), false, "")
			return
		}
		channelID = body.ChannelID
		if len(body.Params) > 0 && string(body.Params) != "null" {
			if jerr := json.Unmarshal(body.Params, &rawParams); jerr != nil {
				fail(400, "bad_params", "params 不是合法 JSON 对象: "+jerr.Error(), false, "")
				return
			}
		}
	}
	if rawParams == nil {
		rawParams = map[string]any{}
	}
	// JSON 请求里出现文件类参数（本地路径）→ 拒绝（必须 multipart 上传，W3-96）。
	if !isMultipart {
		if jerr := RejectFileParamsInJSON(tv.ToolID, pt, rawParams); jerr != nil {
			fail(400, "bad_params", jerr.Error(), false, invID)
			return
		}
	}

	// 2) 校验并按参数表规范化。
	vals, verr := ValidateParams(tv.ToolID, pt, rawParams, files)
	if verr != nil {
		fail(400, "bad_params", verr.Error(), true, invID)
		return
	}
	// 可选参数补 manifest 声明的 default（CLI 端无 JSON Schema default 语义）。
	clampOptionalDefault(pt, vals)

	// 3) 输出参数：agent-hook 生成 out 下路径/目录并强制注入（调用方不得指定）。
	outFile, outDir := pt.OutputParams()
	outRoot := filepath.Join(s.Store.FilesDir(), invID, "out")
	if outFile != "" || outDir != "" {
		if err := os.MkdirAll(outRoot, 0o700); err != nil {
			fail(500, "server", "创建输出目录失败", true, invID)
			return
		}
		if outFile != "" {
			vals[outFile] = filepath.Join(outRoot, outFile)
		}
		if outDir != "" {
			vals[outDir] = outRoot
		}
	}

	// 4) 转成 CLI 参数数组（`--` 之后）。
	args, berr := BuildArgs(pt, vals)
	if berr != nil {
		fail(400, "bad_params", berr.Error(), true, invID)
		return
	}
	rec.Params, _ = json.Marshal(rawParams)

	// 5) 调 core 内部命令通道：core 只负责选号/注入上下文/spawn 插件 CLI。
	res, code, xerr := s.toolExec(tv.PluginID, tv.ToolID, args, channelID, tv.AccountRequired, tv.TimeoutSeconds)
	if xerr != nil {
		kind := "server"
		if ie, ok := xerr.(*invokeError); ok {
			kind = ie.kind
			if kind == "" {
				kind = "server"
			}
			rec.Message = ie.msg
			code = ie.code
		} else {
			rec.Message = xerr.Error()
		}
		fail(code, kind, rec.Message, true, invID)
		return
	}
	if res.TimedOut {
		fail(504, "idle_timeout", "工具执行超时", true, invID)
		return
	}
	rec.DurationMs = res.Duration
	rec.Stderr = res.Stderr
	if res.ExitCode != 0 {
		// 退出码非 0：优先看 stdout 里的统一错误信封，否则按退出码映射。
		var env map[string]json.RawMessage
		if json.Unmarshal([]byte(strings.TrimSpace(res.Stdout)), &env) == nil {
			var e struct {
				OK    *bool  `json:"ok"`
				Code  string `json:"code"`
				Error string `json:"error"`
			}
			_ = json.Unmarshal([]byte(res.Stdout), &e)
			if e.OK != nil && !*e.OK {
				kind := orDefault(e.Code, exitKind(res.ExitCode))
				fail(statusForCode(kind), kind, orDefault(e.Error, strings.TrimSpace(res.Stderr)), true, invID)
				return
			}
		}
		kind := exitKind(res.ExitCode)
		msg := strings.TrimSpace(res.Stderr)
		if msg == "" {
			msg = strings.TrimSpace(res.Stdout)
		}
		if msg == "" {
			msg = fmt.Sprintf("工具退出码 %d", res.ExitCode)
		}
		fail(statusForCode(kind), kind, msg, true, invID)
		return
	}

	// 6) 解析 stdout 的单个 JSON 对象（统一信封或普通对象均接受）。
	raw := bytes.TrimSpace([]byte(res.Stdout))
	if len(raw) == 0 || raw[0] != '{' {
		fail(502, "bad_params", "工具 stdout 必须是单个 JSON 对象", true, invID)
		return
	}
	var probe map[string]json.RawMessage
	if jerr := json.Unmarshal(raw, &probe); jerr != nil {
		fail(502, "bad_params", "工具 stdout 不是合法 JSON 对象: "+jerr.Error(), true, invID)
		return
	}
	var env struct {
		OK          *bool           `json:"ok"`
		Code        string          `json:"code"`
		Data        json.RawMessage `json:"data"`
		Error       string          `json:"error"`
		OutputFiles []string        `json:"output_files"`
	}
	_ = json.Unmarshal(raw, &env)
	if env.OK == nil {
		// 普通 JSON 对象：包成统一信封。
		env.OK = boolPtr(true)
		env.Code = "ok"
		env.Data = raw
	}
	rec.Result = raw
	rec.OK = *env.OK
	rec.Code = env.Code
	if !*env.OK {
		kind := orDefault(env.Code, "server")
		rec.ErrKind = kind
		rec.Message = env.Error
		rec.TimeMs = time.Since(start).Milliseconds()
		s.Store.AppendRecord(rec)
		s.cleanInvocation(invID)
		writeErrCode(w, statusForCode(kind), kind, env.Error)
		return
	}
	// 7) 输出文件清单校验（声明了输出参数时：必须显式提供 output_files，不靠列目录）。
	var outFiles []map[string]any
	if outFile != "" || outDir != "" {
		if env.OutputFiles == nil {
			fail(502, "bad_params", "声明了文件输出的工具必须在 stdout JSON 中提供 output_files 清单", true, invID)
			return
		}
		outFiles, err = s.buildOutputFiles(invID, outFile != "", env.OutputFiles)
		if err != nil {
			fail(502, "bad_params", err.Error(), true, invID)
			return
		}
		rec.OutputFiles = env.OutputFiles
	}
	resp := map[string]any{
		"ok":   true,
		"code": orDefault(env.Code, "ok"),
		"data": json.RawMessage(env.Data),
	}
	if outFiles != nil {
		resp["output_files"] = outFiles
	}
	rec.TimeMs = time.Since(start).Milliseconds()
	s.Store.AppendRecord(rec)
	writeJSON(w, resp)
}

func boolPtr(v bool) *bool { return &v }

func orDefault(s, d string) string {
	if s == "" {
		return d
	}
	return s
}

// exitKind 把工具 CLI 退出码映射成 errkind 词表（推荐复用 WEB_CLI_CONTRACT 的 8 值语义）。
func exitKind(code int) string {
	switch code {
	case 2:
		return "bad_params"
	case 3:
		return "auth"
	case 4:
		return "client"
	case 5:
		return "truncated"
	case 6:
		return "soft_rate"
	case 7:
		return "not_supported"
	default:
		return "server"
	}
}

// statusForCode 把工具结果 code 映射成 HTTP 状态码（沿用 errkind 词表）。
func statusForCode(code string) int {
	switch code {
	case "not_supported":
		return http.StatusNotImplemented
	case "bad_params", "content_blocked", "model_blocked", "prompt_too_long", "image_invalid", "passthrough":
		return http.StatusBadRequest
	case "session_dead", "auth":
		return http.StatusUnauthorized
	case "soft_rate", "queued":
		return http.StatusTooManyRequests
	case "idle_timeout":
		return http.StatusGatewayTimeout
	default:
		return http.StatusBadGateway
	}
}

// parseMultipart 流式解析 multipart（W3-96）：
//   - 字段 `params`：JSON 对象（就是参数表里的 params），只放非文件参数；
//   - 字段 `channel_id`：可选；
//   - 其它字段名 = 文件参数名（file 一个 / file[] 可重复），落盘到
//     <data>/tool_files/<invID>/in/<参数名>/<安全文件名>，按参数分目录避免同名覆盖。
func (s *Server) parseMultipart(w http.ResponseWriter, r *http.Request, invID string, pt ParamTable) (map[string]any, string, map[string][]string, error) {
	r.Body = http.MaxBytesReader(w, r.Body, maxBody)
	mr, err := r.MultipartReader()
	if err != nil {
		return nil, "", nil, fmt.Errorf("解析 multipart 失败: %v", err)
	}
	inRoot := filepath.Join(s.Store.FilesDir(), invID, "in")
	params := map[string]any{}
	files := map[string][]string{}
	channelID := ""
	single, multi := pt.InputFileParams()
	isFileParam := map[string]bool{}
	for _, n := range single {
		isFileParam[n] = true
	}
	for _, n := range multi {
		isFileParam[n] = true
	}
	seq := 0
	for {
		part, err := mr.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, "", nil, fmt.Errorf("读取 multipart 失败: %v", err)
		}
		name := part.FormName()
		switch {
		case name == "params":
			b, _ := io.ReadAll(io.LimitReader(part, maxBody))
			part.Close()
			if len(bytes.TrimSpace(b)) > 0 {
				if jerr := json.Unmarshal(b, &params); jerr != nil {
					return nil, "", nil, fmt.Errorf("params 字段不是合法 JSON 对象: %v", jerr)
				}
			}
		case name == "channel_id":
			b, _ := io.ReadAll(io.LimitReader(part, 4096))
			part.Close()
			channelID = strings.TrimSpace(string(b))
		case isFileParam[name]:
			if err := os.MkdirAll(filepath.Join(inRoot, name), 0o700); err != nil {
				part.Close()
				return nil, "", nil, fmt.Errorf("创建输入目录失败: %v", err)
			}
			clean := sanitizeFileName(part.FileName())
			if clean == "" {
				seq++
				clean = fmt.Sprintf("file-%d", seq)
			}
			dst := filepath.Join(inRoot, name, clean)
			// 同名文件（file[] 多次上传）加序号避让，不覆盖。
			for i := 1; ; i++ {
				if _, err := os.Stat(dst); os.IsNotExist(err) {
					break
				}
				dst = filepath.Join(inRoot, name, fmt.Sprintf("%d-%s", i, clean))
			}
			f, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0o600)
			if err != nil {
				part.Close()
				return nil, "", nil, fmt.Errorf("写入附件失败: %v", err)
			}
			_, cerr := io.Copy(f, part)
			f.Close()
			part.Close()
			if cerr != nil {
				return nil, "", nil, fmt.Errorf("写入附件失败: %v", cerr)
			}
			files[name] = append(files[name], dst)
		default:
			part.Close()
			return nil, "", nil, fmt.Errorf("multipart 字段 %q 既不是 params/channel_id，也不是声明的文件参数", name)
		}
	}
	return params, channelID, files, nil
}

// sanitizeFileName 清洗上传文件名：只保留基名，去掉危险字符。
func sanitizeFileName(name string) string {
	name = strings.ReplaceAll(name, "\\", "/")
	if i := strings.LastIndex(name, "/"); i >= 0 {
		name = name[i+1:]
	}
	name = strings.TrimSpace(name)
	if name == "." || name == ".." {
		return ""
	}
	name = strings.Map(func(r rune) rune {
		if r < 32 || strings.ContainsRune(`:*?"<>|`, r) {
			return '_'
		}
		return r
	}, name)
	return name
}

// buildOutputFiles 校验插件 stdout 的 output_files 清单并组装下载链接（W3-96）。
// 路径相对本次 invocation 的 out 目录，必须存在、不得越界、不得是符号链接/目录。
func (s *Server) buildOutputFiles(invID string, hasOutputFile bool, rels []string) ([]map[string]any, error) {
	base := filepath.Join(s.Store.FilesDir(), invID, "out")
	out := make([]map[string]any, 0, len(rels))
	seen := map[string]bool{}
	for _, rel := range rels {
		rel = filepath.ToSlash(rel)
		if rel == "" || strings.HasPrefix(rel, "/") || strings.Contains(rel, "..") || strings.Contains(rel, "\\") {
			return nil, fmt.Errorf("output_files 含非法路径: %q", rel)
		}
		if seen[rel] {
			return nil, fmt.Errorf("output_files 路径重复: %q", rel)
		}
		seen[rel] = true
		full := filepath.Join(base, filepath.FromSlash(rel))
		fi, err := os.Lstat(full)
		if err != nil || fi.Mode()&os.ModeSymlink != 0 || fi.IsDir() {
			return nil, fmt.Errorf("output_files 列出的文件不存在或非法: %q", rel)
		}
		absBase, _ := filepath.Abs(base)
		absFull, _ := filepath.Abs(full)
		if !strings.HasPrefix(absFull, absBase+string(filepath.Separator)) {
			return nil, fmt.Errorf("output_files 路径越界: %q", rel)
		}
		out = append(out, map[string]any{
			"path": rel,
			"url":  "/tool_downloads/" + invID + "/out/" + rel,
			"size": fi.Size(),
		})
	}
	if hasOutputFile && len(out) == 0 {
		return nil, fmt.Errorf("声明了 output_file 但 output_files 为空")
	}
	return out, nil
}

// cleanInvocation 删除一次调用的文件目录（失败时清理）。
func (s *Store) CleanInvocation(id string) { _ = os.RemoveAll(filepath.Join(s.FilesDir(), id)) }
func (s *Server) cleanInvocation(id string) {
	if id != "" {
		s.Store.CleanInvocation(id)
	}
}

// handleDownload GET/HEAD /tool_downloads/<invID>/out/<rel>。
func (s *Server) handleDownload(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		writeErr(w, 405, "方法不允许")
		return
	}
	rest := strings.TrimPrefix(r.URL.Path, "/tool_downloads/")
	parts := strings.SplitN(rest, "/", 3)
	if len(parts) < 3 {
		writeErr(w, 404, "文件不存在")
		return
	}
	invID, kind, rel := parts[0], parts[1], parts[2]
	if !validInvID(invID) || kind != "out" {
		writeErr(w, 404, "文件不存在")
		return
	}
	rel = filepath.FromSlash(rel)
	if strings.Contains(rel, "..") || filepath.IsAbs(rel) {
		writeErr(w, 400, "非法路径")
		return
	}
	base := filepath.Join(s.Store.FilesDir(), invID, kind)
	full := filepath.Join(base, rel)
	absBase, _ := filepath.Abs(base)
	absFull, _ := filepath.Abs(full)
	if !strings.HasPrefix(absFull, absBase+string(filepath.Separator)) {
		writeErr(w, 400, "非法路径")
		return
	}
	fi, err := os.Lstat(full)
	if err != nil || fi.Mode()&os.ModeSymlink != 0 || fi.IsDir() {
		writeErr(w, 404, "文件不存在")
		return
	}
	http.ServeFile(w, r, full)
}

var invIDRe = regexp.MustCompile(`^[0-9a-f]{24}$`)

func validInvID(id string) bool { return invIDRe.MatchString(id) }

// ---- 管理面（/api/tools*，经 /ext/agent/api/... 反代，admin 鉴权） ----

func (s *Server) handleAdminTools(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, 405, "方法不允许")
		return
	}
	list, err := s.allTools()
	if err != nil {
		writeErr(w, 502, err.Error())
		return
	}
	writeJSON(w, list)
}

func (s *Server) handleAdminConfig(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost && r.Method != http.MethodPut {
		writeErr(w, 405, "方法不允许")
		return
	}
	var req struct {
		PluginID string `json:"plugin_id"`
		ToolID   string `json:"tool_id"`
		Enabled  bool   `json:"enabled"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
		writeErr(w, 400, "请求体解析失败: "+err.Error())
		return
	}
	if req.PluginID == "" || !meta.ValidToolID(req.ToolID) {
		writeErr(w, 400, "参数非法：plugin_id 非空，tool_id 需匹配 ^[a-z][a-z0-9-]{1,40}$")
		return
	}
	tv, _, err := s.findTool(req.PluginID, req.ToolID)
	if err != nil {
		writeErr(w, 502, err.Error())
		return
	}
	if tv == nil {
		writeErr(w, 400, fmt.Sprintf("插件 %s 未声明工具 %s", req.PluginID, req.ToolID))
		return
	}
	if tv.EnablePolicy == meta.ToolRequired && !req.Enabled {
		writeErr(w, 400, fmt.Sprintf("工具 %s/%s 为 required，不可关闭", req.PluginID, req.ToolID))
		return
	}
	if err := s.Store.SetSwitch(req.PluginID+"/"+req.ToolID, req.Enabled); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, map[string]any{"ok": true, "enabled": req.Enabled})
}

func (s *Server) handleAdminLog(w http.ResponseWriter, r *http.Request) {
	days, _ := strconv.Atoi(r.URL.Query().Get("days"))
	if days <= 0 {
		days = 7
	}
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit <= 0 {
		limit = 50
	}
	sum := s.Store.Summarize(days)
	recent := s.Store.QueryRecords(days, limit)
	if recent == nil {
		recent = []Record{}
	}
	writeJSON(w, map[string]any{
		"days": sum.Days, "total": sum.Total, "ok": sum.OK, "failed": sum.Failed, "avg_ms": sum.AvgMs,
		"by_tool": sum.ByTool, "by_plugin": sum.ByPlugin, "recent": recent,
	})
}

func (s *Server) handleAdminStorage(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, 405, "方法不允许")
		return
	}
	writeJSON(w, s.Store.Storage())
}

func (s *Server) handleAdminStorageClean(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, 405, "方法不允许")
		return
	}
	n, bytes := s.Store.CleanOld()
	writeJSON(w, map[string]any{"ok": true, "removed": n, "bytes": bytes, "storage": s.Store.Storage()})
}
