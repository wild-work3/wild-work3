package v1

import (
	"encoding/json"
	"testing"

	"wild-work3/main/protocol/chat"
)

func TestAnthropicResultOrder(t *testing.T) {
	m := decode(t, `{"role":"user","content":[{"type":"text","text":"before"},{"type":"tool_result","tool_use_id":"a","content":"A"},{"type":"text","text":"middle"},{"type":"tool_result","tool_use_id":"b","content":"B"},{"type":"text","text":"after"}]}`)
	got := convertAnthropicMessage(m)
	if len(got) != 5 {
		t.Fatalf("messages: %#v", got)
	}
	for i, want := range []string{"before", "A", "middle", "B", "after"} {
		msg := got[i].(map[string]any)
		if msg["content"] != want {
			t.Errorf("%d: %#v", i, msg)
		}
		if i%2 == 1 && msg["role"] != "tool" || i%2 == 0 && msg["role"] != "user" {
			t.Errorf("%d role: %#v", i, msg)
		}
	}
}

func TestResponsesToolFragmentsAndFallbackModel(t *testing.T) {
	acc := &chat.Accumulator{}
	for _, raw := range []string{`{"index":0,"id":"call_1","name":"lookup","type":"function"}`, `{"index":0,"arguments_fragment":"{\"q\":"}`, `{"index":0,"arguments_fragment":"1}"}`} {
		var f map[string]any
		if err := json.Unmarshal([]byte(raw), &f); err != nil {
			t.Fatal(err)
		}
		acc.Add("tool_call.delta", f)
	}
	resp := buildResponsesResponse("r", "fallback/model", acc, nil)
	if resp["model"] != "fallback/model" {
		t.Fatal(resp)
	}
	output := resp["output"].([]any)[0].(map[string]any)
	if output["call_id"] != "call_1" || output["name"] != "lookup" || output["arguments"] != `{"q":1}` {
		t.Fatal(output)
	}
}
