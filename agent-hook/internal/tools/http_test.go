package tools

import (
	"bytes"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"wild-work3/main/protocol/meta"
)

// fakeCore 模拟 core /internal/plugins 与 /internal/tool-exec。
// exec 收到的是 core 侧会看到的 tool-exec 请求（tool_id + 已转换的 args 数组）。
type coreExecReq struct {
	PluginID        string   `json:"plugin_id"`
	ToolID          string   `json:"tool_id"`
	Args            []string `json:"args"`
	ChannelID       string   `json:"channel_id"`
	AccountRequired bool     `json:"account_required"`
}

func fakeCore(t *testing.T, m meta.Manifest, exec func(req coreExecReq) (int, string)) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/internal/plugins":
			_ = json.NewEncoder(w).Encode([]coreManifest{{PluginID: m.ID, Manifest: m}})
		case "/internal/tool-exec":
			var req coreExecReq
			_ = json.NewDecoder(r.Body).Decode(&req)
			code, body := exec(req)
			w.WriteHeader(code)
			_, _ = w.Write([]byte(body))
		default:
			http.NotFound(w, r)
		}
	}))
}

// okExec 返回一个成功执行结果（stdout 为给定 JSON）。
func okExec(stdout string) func(coreExecReq) (int, string) {
	return func(coreExecReq) (int, string) {
		b, _ := json.Marshal(execResult{ExitCode: 0, Stdout: stdout})
		return 200, string(b)
	}
}

func newTestServer(t *testing.T, coreURL string) (*Server, *http.ServeMux) {
	t.Helper()
	dir := t.TempDir()
	s := &Server{Store: NewStore(dir), CoreURL: coreURL}
	mux := http.NewServeMux()
	s.Routes(mux)
	return s, mux
}

func argsOf(req coreExecReq) string { return strings.Join(req.Args, " ") }

func TestToolsCatalogAndSwitch(t *testing.T) {
	m := meta.Manifest{ID: "p", Tools: []meta.Tool{
		{ID: "plain", Description: "d", EnablePolicy: meta.ToolRequiredDefaultOn},
		{ID: "off", Description: "d"},
	}}
	core := fakeCore(t, m, okExec(`{"ok":true,"code":"ok","data":{}}`))
	defer core.Close()
	_, mux := newTestServer(t, core.URL)

	// GET /tools 只列已启用
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest("GET", "/tools", nil))
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"plain"`) || strings.Contains(w.Body.String(), `"off"`) {
		t.Fatalf("catalog: %d %s", w.Code, w.Body.String())
	}
	// 管理面开关
	w = httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest("POST", "/api/tools/config", strings.NewReader(`{"plugin_id":"p","tool_id":"off","enabled":true}`)))
	if w.Code != 200 {
		t.Fatalf("config: %d %s", w.Code, w.Body.String())
	}
	w = httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest("GET", "/tools/p", nil))
	if !strings.Contains(w.Body.String(), `"off"`) {
		t.Fatalf("开关后应可见: %s", w.Body.String())
	}
}

// 无文件参数：JSON params 转成 --name value（数组重复、布尔、整数、json）。
func TestToolJSONParamsToArgs(t *testing.T) {
	m := meta.Manifest{ID: "p", Tools: []meta.Tool{{
		ID: "query", Description: "d", EnablePolicy: meta.ToolRequiredDefaultOn,
		Params: map[string]meta.ToolParam{
			"text":    {Type: meta.ToolParamString, Required: true},
			"limit":   {Type: meta.ToolParamInteger},
			"verbose": {Type: meta.ToolParamBoolean},
			"tags":    {Type: meta.ToolParamStringList},
			"meta":    {Type: meta.ToolParamJSON},
		},
	}}}
	var got coreExecReq
	core := fakeCore(t, m, func(r coreExecReq) (int, string) {
		got = r
		return okExec(`{"items":[1],"total":1}`)(r)
	})
	defer core.Close()
	_, mux := newTestServer(t, core.URL)
	body := `{"params":{"text":"hello","limit":20,"verbose":true,"tags":["a","b"],"meta":{"k":1}}}`
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest("POST", "/tools/p/query", strings.NewReader(body)))
	if w.Code != 200 {
		t.Fatalf("invoke: %d %s", w.Code, w.Body.String())
	}
	// core 收到的是转换后的 CLI 参数数组
	want := "--limit 20 --meta {\"k\":1} --tags a --tags b --text hello --verbose"
	if argsOf(got) != want || got.ToolID != "query" {
		t.Fatalf("args 不对:\n got=%q\nwant=%q", argsOf(got), want)
	}
	// 普通 JSON 对象被包成统一信封
	var resp map[string]any
	if json.Unmarshal(w.Body.Bytes(), &resp) != nil || resp["ok"] != true || resp["code"] != "ok" {
		t.Fatalf("应包成统一信封: %s", w.Body.String())
	}
	data, _ := resp["data"].(map[string]any)
	if data["total"] != float64(1) {
		t.Fatalf("data 应保留原结果: %v", resp)
	}
}

// 未知参数 / 缺必填 / 类型不符 → 400 bad_params，且不调用 core。
func TestToolParamsValidation(t *testing.T) {
	m := meta.Manifest{ID: "p", Tools: []meta.Tool{{
		ID: "q", Description: "d", EnablePolicy: meta.ToolRequiredDefaultOn,
		Params: map[string]meta.ToolParam{
			"limit": {Type: meta.ToolParamInteger, Required: true},
		},
	}}}
	called := false
	core := fakeCore(t, m, func(r coreExecReq) (int, string) {
		called = true
		return okExec(`{}`)(r)
	})
	defer core.Close()
	_, mux := newTestServer(t, core.URL)
	for _, tc := range []struct{ body, want string }{
		{`{"params":{"nope":1}}`, "不支持参数"},
		{`{"params":{}}`, "缺少必填参数"},
		{`{"params":{"limit":"abc"}}`, "应为整数"},
	} {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest("POST", "/tools/p/q", strings.NewReader(tc.body)))
		if w.Code != 400 || !strings.Contains(w.Body.String(), tc.want) {
			t.Fatalf("%s: 应 400 含 %q: %d %s", tc.body, tc.want, w.Code, w.Body.String())
		}
	}
	if called {
		t.Fatal("参数校验失败不应调用 core")
	}
}

// multipart：params 字段 + 文件字段名=参数名；落盘路径作为 --<参数名> 传给 CLI；
// 输出参数由 agent-hook 注入，stdout 的 output_files 转为下载清单。
func TestToolMultipartFileInputOutput(t *testing.T) {
	m := meta.Manifest{ID: "p", Tools: []meta.Tool{{
		ID: "convert", Description: "d", EnablePolicy: meta.ToolRequiredDefaultOn,
		Params: map[string]meta.ToolParam{
			"src": {Type: meta.ToolParamFile, Required: true},
			"out": {Type: meta.ToolParamOutputFile},
		},
	}}}
	var got coreExecReq
	core := fakeCore(t, m, func(r coreExecReq) (int, string) {
		got = r
		// 模拟插件 CLI：从 args 里找到 --src 的落盘路径与 --out 的输出路径
		vals := parseArgsForTest(r.Args)
		b, err := os.ReadFile(vals["src"])
		if err != nil {
			return 200, `{"exit_code":1,"stderr":"读不到输入文件"}`
		}
		if err := os.WriteFile(vals["out"], append([]byte("OUT:"), b...), 0o600); err != nil {
			return 200, `{"exit_code":1,"stderr":"写输出失败"}`
		}
		return okExec(`{"ok":true,"code":"ok","data":{"size":5},"output_files":["out"]}`)(r)
	})
	defer core.Close()
	_, mux := newTestServer(t, core.URL)

	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	_ = mw.WriteField("params", `{}`)
	fw, _ := mw.CreateFormFile("src", "../evil/input.txt")
	_, _ = fw.Write([]byte("hello"))
	_ = mw.Close()
	req := httptest.NewRequest("POST", "/tools/p/convert", &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	if w.Code != 200 {
		t.Fatalf("multipart invoke: %d %s", w.Code, w.Body.String())
	}
	var resp struct {
		OK          bool             `json:"ok"`
		OutputFiles []map[string]any `json:"output_files"`
	}
	if json.Unmarshal(w.Body.Bytes(), &resp) != nil || !resp.OK || len(resp.OutputFiles) != 1 {
		t.Fatalf("响应不对: %s", w.Body.String())
	}
	// CLI 收到的 --src 是落盘路径（不是上传文件名，也不能越界）
	vals := parseArgsForTest(got.Args)
	if !strings.Contains(vals["src"], filepath.Join("in", "src")) || strings.Contains(vals["src"], "..evil") {
		t.Fatalf("--src 应为落盘路径: %q", vals["src"])
	}
	url, _ := resp.OutputFiles[0]["url"].(string)
	if !strings.HasPrefix(url, "/tool_downloads/") {
		t.Fatalf("下载地址不对: %v", resp.OutputFiles)
	}
	dl := httptest.NewRecorder()
	mux.ServeHTTP(dl, httptest.NewRequest("GET", url, nil))
	if dl.Code != 200 || dl.Body.String() != "OUT:hello" {
		t.Fatalf("下载: %d %q", dl.Code, dl.Body.String())
	}
}

// file[] 多文件：同名开关重复、保序；重复文件名不覆盖。
func TestToolMultiFileInput(t *testing.T) {
	m := meta.Manifest{ID: "p", Tools: []meta.Tool{{
		ID: "merge", Description: "d", EnablePolicy: meta.ToolRequiredDefaultOn,
		Params: map[string]meta.ToolParam{"files": {Type: meta.ToolParamFileList, Required: true}},
	}}}
	var got coreExecReq
	core := fakeCore(t, m, func(r coreExecReq) (int, string) {
		got = r
		return okExec(`{"ok":true,"code":"ok","data":{}}`)(r)
	})
	defer core.Close()
	_, mux := newTestServer(t, core.URL)
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	_ = mw.WriteField("params", `{}`)
	for _, content := range []string{"A", "B"} {
		fw, _ := mw.CreateFormFile("files", "same.txt")
		_, _ = fw.Write([]byte(content))
	}
	_ = mw.Close()
	req := httptest.NewRequest("POST", "/tools/p/merge", &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	if w.Code != 200 {
		t.Fatalf("合并上传: %d %s", w.Code, w.Body.String())
	}
	var paths []string
	for i, a := range got.Args {
		if a == "--files" && i+1 < len(got.Args) {
			paths = append(paths, got.Args[i+1])
		}
	}
	if len(paths) != 2 || paths[0] == paths[1] {
		t.Fatalf("两个同名上传应各自落盘不覆盖: %v", paths)
	}
	if b, _ := os.ReadFile(paths[0]); string(b) != "A" {
		t.Fatalf("第一个文件内容不对: %q", b)
	}
	if b, _ := os.ReadFile(paths[1]); string(b) != "B" {
		t.Fatalf("第二个文件内容不对: %q", b)
	}
}

// JSON 里直接给文件参数（服务器本地路径）→ 400（必须 multipart 上传）。
func TestToolJSONRejectsFileParam(t *testing.T) {
	m := meta.Manifest{ID: "p", Tools: []meta.Tool{{
		ID: "convert", Description: "d", EnablePolicy: meta.ToolRequiredDefaultOn,
		Params: map[string]meta.ToolParam{"src": {Type: meta.ToolParamFile}},
	}}}
	core := fakeCore(t, m, okExec(`{"ok":true}`))
	defer core.Close()
	_, mux := newTestServer(t, core.URL)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest("POST", "/tools/p/convert", strings.NewReader(`{"params":{"src":"/etc/passwd"}}`)))
	if w.Code != 400 || !strings.Contains(w.Body.String(), "multipart") {
		t.Fatalf("JSON 直接路径应 400: %d %s", w.Code, w.Body.String())
	}
	// multipart 里未知字段应拒绝
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	_ = mw.WriteField("params", `{}`)
	fw, _ := mw.CreateFormFile("bogus", "a.txt")
	_, _ = fw.Write([]byte("x"))
	_ = mw.Close()
	req := httptest.NewRequest("POST", "/tools/p/convert", &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	w = httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	if w.Code != 400 || !strings.Contains(w.Body.String(), "bogus") {
		t.Fatalf("未知附件字段应 400: %d %s", w.Code, w.Body.String())
	}
}

// 退出码与信封：非 0 退出码 + 信封 code=bad_params → 400；无 output_files → 502。
func TestToolExitCodeAndOutputFilesRequired(t *testing.T) {
	m := meta.Manifest{ID: "p", Tools: []meta.Tool{{
		ID: "gen", Description: "d", EnablePolicy: meta.ToolRequiredDefaultOn,
		Params: map[string]meta.ToolParam{"out": {Type: meta.ToolParamOutputDir}},
	}}}
	// 1) 声明输出参数却缺 output_files
	core := fakeCore(t, m, okExec(`{"ok":true,"code":"ok","data":{}}`))
	_, mux := newTestServer(t, core.URL)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest("POST", "/tools/p/gen", strings.NewReader(`{"params":{}}`)))
	if w.Code != 502 || !strings.Contains(w.Body.String(), "output_files") {
		t.Fatalf("缺 output_files 应报错: %d %s", w.Code, w.Body.String())
	}
	core.Close()

	// 2) 非 0 退出码 + 统一错误信封 → 按 code 映射状态码
	core2 := fakeCore(t, m, func(coreExecReq) (int, string) {
		b, _ := json.Marshal(execResult{ExitCode: 2, Stdout: `{"ok":false,"code":"bad_params","error":"参数不对"}`})
		return 200, string(b)
	})
	defer core2.Close()
	_, mux2 := newTestServer(t, core2.URL)
	w = httptest.NewRecorder()
	mux2.ServeHTTP(w, httptest.NewRequest("POST", "/tools/p/gen", strings.NewReader(`{"params":{}}`)))
	if w.Code != 400 || !strings.Contains(w.Body.String(), "参数不对") {
		t.Fatalf("信封 code=bad_params 应 400: %d %s", w.Code, w.Body.String())
	}
	// 3) 非 0 退出码无信封 → 按退出码 3→401
	core3 := fakeCore(t, m, func(coreExecReq) (int, string) {
		b, _ := json.Marshal(execResult{ExitCode: 3, Stderr: "登录过期"})
		return 200, string(b)
	})
	defer core3.Close()
	_, mux3 := newTestServer(t, core3.URL)
	w = httptest.NewRecorder()
	mux3.ServeHTTP(w, httptest.NewRequest("POST", "/tools/p/gen", strings.NewReader(`{"params":{}}`)))
	if w.Code != 401 || !strings.Contains(w.Body.String(), "登录过期") {
		t.Fatalf("退出码 3 应 401: %d %s", w.Code, w.Body.String())
	}
}

// 详情：文件参数的 few-shot 为 multipart；无文件参数为 JSON；含 output_files 说明。
func TestToolDetailFewShot(t *testing.T) {
	m := meta.Manifest{ID: "p", Tools: []meta.Tool{
		{ID: "plain", Description: "d", EnablePolicy: meta.ToolRequiredDefaultOn,
			Params: map[string]meta.ToolParam{"x": {Type: meta.ToolParamString, Required: true}}},
		{ID: "filed", Description: "d", EnablePolicy: meta.ToolRequiredDefaultOn,
			Params: map[string]meta.ToolParam{
				"doc": {Type: meta.ToolParamFile, Required: true},
				"out": {Type: meta.ToolParamOutputDir},
			}},
	}}
	core := fakeCore(t, m, okExec(`{}`))
	defer core.Close()
	_, mux := newTestServer(t, core.URL)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest("GET", "/tools/p/filed", nil))
	if w.Code != 200 {
		t.Fatalf("detail: %d %s", w.Code, w.Body.String())
	}
	var tv ToolView
	_ = json.Unmarshal(w.Body.Bytes(), &tv)
	if tv.Invoke == nil || tv.Invoke.ContentType != "multipart/form-data" {
		t.Fatalf("文件工具应为 multipart 示例: %s", w.Body.String())
	}
	ex := tv.Invoke.Examples[0].Curl
	for _, want := range []string{"-F 'params=", "-F 'doc=@", "output_files"} {
		if !strings.Contains(ex+tv.Invoke.Examples[0].Note+tv.Invoke.OutputFiles, want) {
			t.Errorf("few-shot 缺少 %q: %s | %s", want, ex, tv.Invoke.Examples[0].Note)
		}
	}
	w = httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest("GET", "/tools/p/plain", nil))
	var tv2 ToolView
	_ = json.Unmarshal(w.Body.Bytes(), &tv2)
	if tv2.Invoke == nil || tv2.Invoke.ContentType != "application/json" || len(tv2.Invoke.Examples) != 1 {
		t.Fatalf("普通工具应为 JSON 示例: %s", w.Body.String())
	}
}

func TestStorageCleanOnlyOld(t *testing.T) {
	s := NewStore(t.TempDir())
	dir := filepath.Join(s.FilesDir(), "abc", "out")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	old := filepath.Join(dir, "old.txt")
	fresh := filepath.Join(dir, "fresh.txt")
	_ = os.WriteFile(old, []byte("old"), 0o600)
	_ = os.WriteFile(fresh, []byte("new"), 0o600)
	past := timeNowMinus48h()
	_ = os.Chtimes(old, past, past)
	info := s.Storage()
	if info.Files != 2 || info.OldFiles != 1 {
		t.Fatalf("统计不对: %+v", info)
	}
	n, _ := s.CleanOld()
	if n != 1 {
		t.Fatalf("应只删 1 个旧文件: %d", n)
	}
	if _, err := os.Stat(fresh); err != nil {
		t.Fatalf("新文件不应被删: %v", err)
	}
	if _, err := os.Stat(old); !os.IsNotExist(err) {
		t.Fatalf("旧文件应被删")
	}
}

// parseArgsForTest 把 `--name value` 参数数组解析成 map（测试用）。
func parseArgsForTest(args []string) map[string]string {
	out := map[string]string{}
	for i := 0; i < len(args); i++ {
		if strings.HasPrefix(args[i], "--") && i+1 < len(args) {
			out[strings.TrimPrefix(args[i], "--")] = args[i+1]
			i++
		}
	}
	return out
}
