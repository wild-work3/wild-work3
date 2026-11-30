package v1

// trace.go 把 gateway 侧的可观测点接进 cli.Tracer（W3-59）。
//
// 目标：用户报「某个渠道答得不对 / 报错了」时，能直接从
// `<data>/logs/trace@gateway@<date>.jsonl` 里看到：
//   1. 客户端原始请求体（归一化前）与归一化后的模型/消息数；
//   2. core 推上来的每一条事件（含 error 的 kind/scope）；
//   3. 最终结果或错误。
// 头信息一律脱敏（Authorization/x-api-key 等），正文原样落盘。

import (
	"encoding/json"
	"net/http"

	"wild-work3/main/protocol/cli"
)

// trace 返回 tracer；未开启时为 nil，所有方法可安全调用。
func (h *Handler) trace() *cli.Tracer { return h.Trace }

// traceHeaders 提取请求头（脱敏发生在 Tracer 内部）。
func traceHeaders(r *http.Request) map[string]string {
	out := make(map[string]string, len(r.Header))
	for k, v := range r.Header {
		if len(v) > 0 {
			out[k] = v[0]
		}
	}
	return out
}

// bodyOf 把请求体转成可落盘形态（受 cli.Tracer 的截断保护）。
func bodyOf(body map[string]any) any {
	b, err := json.Marshal(body)
	if err != nil {
		return nil
	}
	var v any
	if json.Unmarshal(b, &v) == nil {
		return v
	}
	return nil
}
