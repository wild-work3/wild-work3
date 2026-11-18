package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// trace 落盘：请求/响应/事件都写进同一个按日文件，头信息与正文原样（不脱敏）。
func TestTracerWritesRaw(t *testing.T) {
	dir := t.TempDir()
	SetTrace(true)
	defer SetTrace(false)
	tr := Trace(dir, "unit")
	if tr == nil {
		t.Fatal("开启后应返回 tracer")
	}
	tr.Req("POST", "/v1/chat/completions",
		map[string]string{"Authorization": "Bearer sk-secret-1234567890", "Content-Type": "application/json"},
		[]byte(`{"model":"m","messages":[{"role":"user","content":"hi"}]}`))
	tr.Resp(200, map[string]string{"X-Api-Key": "sk-should-mask"}, []byte(`{"ok":true}`), map[string]any{"model": "m"})
	tr.Event("route", map[string]any{"channel": "c1"})
	tr.Frame("text.delta", []byte(`{"content":"你好"}`))
	tr.Error("soft_rate", "account", "限流", map[string]any{"status": 429})
	tr.Close()

	files, _ := filepath.Glob(filepath.Join(dir, "logs", "trace@unit@*.jsonl"))
	if len(files) != 1 {
		t.Fatalf("应落一个按日 trace 文件，得到 %v", files)
	}
	raw, err := os.ReadFile(files[0])
	if err != nil {
		t.Fatal(err)
	}
	s := string(raw)
	for _, want := range []string{`"event":"request"`, `"event":"response"`, `"event":"event"`, `"event":"frame"`, `"event":"error"`, `"src":"unit"`} {
		if !strings.Contains(s, want) {
			t.Errorf("缺少 %s：\n%s", want, s)
		}
	}
	// 不做脱敏（W3-59 定案）：头信息与正文都原样落盘，避免 JSON 编解码开销。
	if !strings.Contains(s, "Bearer sk-secret-1234567890") {
		t.Fatalf("头信息应原样保留（不脱敏），实际:\n%s", s)
	}
	if !strings.Contains(s, "你好") {
		t.Errorf("流式正文应原样落盘:\n%s", s)
	}
	// 每行都是合法 JSON（可按行 grep）
	for _, line := range strings.Split(strings.TrimSpace(s), "\n") {
		var m map[string]any
		if json.Unmarshal([]byte(line), &m) != nil {
			t.Fatalf("坏行: %s", line)
		}
	}
}

// 未开启时 Tracer 为 nil，所有方法可安全链式调用（不为排障开关污染主流程）。
func TestTracerDisabledNoop(t *testing.T) {
	SetTrace(false)
	tr := Trace(t.TempDir(), "unit")
	if tr != nil {
		t.Fatal("关闭时应返回 nil")
	}
	tr.Req("POST", "/x", nil, nil)
	tr.Resp(200, nil, nil, nil)
	tr.Event("e", nil)
	tr.Frame("f", nil)
	tr.Error("k", "s", "m", nil)
	tr.Close()
}

// 超长正文按上限截断并标注原始长度（防 base64 图片撑爆日志）。
func TestTracerTruncatesHugeBody(t *testing.T) {
	dir := t.TempDir()
	SetTrace(true)
	defer SetTrace(false)
	tr := Trace(dir, "unit")
	huge := strings.Repeat("A", traceFieldCap+1000)
	tr.Resp(200, nil, []byte(huge), nil)
	tr.Close()
	files, _ := filepath.Glob(filepath.Join(dir, "logs", "trace@unit@*.jsonl"))
	raw, _ := os.ReadFile(files[0])
	if len(raw) > traceFieldCap+4096 {
		t.Fatalf("落盘体积未被截断: %d 字节", len(raw))
	}
	if !strings.Contains(string(raw), "_truncated_bytes") {
		t.Errorf("应标注截断: %s", string(raw[:200]))
	}
}

// HTML 错误页含裸换行：必须转义成字符串，否则整份 JSONL 结构被打断（实测 jq 报坏行）。
func TestTracerNonJSONBodyStaysOneLine(t *testing.T) {
	dir := t.TempDir()
	SetTrace(true)
	defer SetTrace(false)
	tr := Trace(dir, "unit")
	html := "<html>\r\n<head><title>401</title></head>\r\n<body>denied</body>\r\n</html>\r\n"
	tr.Resp(401, map[string]string{"Content-Type": "text/html"}, []byte(html), nil)
	tr.Close()
	files, _ := filepath.Glob(filepath.Join(dir, "logs", "trace@unit@*.jsonl"))
	raw, _ := os.ReadFile(files[0])
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	if len(lines) != 1 {
		t.Fatalf("非 JSON 响应体必须转义成单行，实际 %d 行：\n%s", len(lines), raw)
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(lines[0]), &m); err != nil {
		t.Fatalf("整行必须是合法 JSON: %v\n%s", err, lines[0])
	}
	if s, _ := m["body"].(string); !strings.Contains(s, "denied") {
		t.Errorf("正文内容应保留: %v", m["body"])
	}
}
