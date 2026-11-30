package v1

import (
	"bufio"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"wild-work3/main/gateway/internal/ipc"
	"wild-work3/main/protocol/jsonl"
)

func TestResponsesIPCChild(t *testing.T) {
	if os.Getenv("RESPONSES_IPC_CHILD") == "" {
		return
	}
	dec := jsonl.NewDecoder(os.Stdin)
	enc := jsonl.NewEncoder(os.Stdout)
	var req jsonl.Msg
	if err := dec.Decode(&req); err != nil {
		os.Exit(2)
	}
	send := func(event, payload string) {
		_ = enc.Encode(&jsonl.Msg{Op: jsonl.OpEvent, ID: req.ID, Event: event, Data: json.RawMessage(payload)})
	}
	switch os.Getenv("RESPONSES_CASE") {
	case "tool":
		send("tool_call.delta", `{"index":0,"arguments_fragment":"{\"a\":"}`)
		send("tool_call.delta", `{"index":0,"id":"call_1","name":"lookup","arguments_fragment":"1}"}`)
	case "mixed":
		send("text.delta", `{"content":"hello"}`)
		send("tool_call.delta", `{"index":0,"id":"call_1","name":"lookup","arguments_fragment":"{}"}`)
	case "fail":
		send("tool_call.delta", `{"index":0,"id":"call_1","name":"lookup"}`)
		_ = enc.Encode(&jsonl.Msg{Op: jsonl.OpResult, ID: req.ID, Error: &jsonl.ErrObj{Kind: "internal", Message: "broken"}})
		return
	}
	ok := true
	_ = enc.Encode(&jsonl.Msg{Op: jsonl.OpResult, ID: req.ID, OK: &ok, Result: json.RawMessage(`{"ok":true}`)})
}

func TestResponsesStreamLifecycle(t *testing.T) {
	for _, tc := range []struct {
		name    string
		types   []string
		indices []int
	}{
		{"tool", []string{"response.created", "response.output_item.added", "response.function_call_arguments.delta", "response.function_call_arguments.done", "response.output_item.done", "response.completed"}, []int{-1, 0, 0, 0, 0, -1}},
		{"mixed", []string{"response.created", "response.output_item.added", "response.output_text.delta", "response.output_item.added", "response.function_call_arguments.delta", "response.output_text.done", "response.output_item.done", "response.function_call_arguments.done", "response.output_item.done", "response.completed"}, []int{-1, 0, 0, 1, 1, 0, 0, 1, 1, -1}},
		{"fail", []string{"response.created", "response.output_item.added", "response.failed"}, []int{-1, 0, -1}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("RESPONSES_IPC_CHILD", "1")
			t.Setenv("RESPONSES_CASE", tc.name)
			core := ipc.New(os.Args[0], "-test.run=^TestResponsesIPCChild$")
			defer core.Stop()
			h := &Handler{IPC: core}
			w := httptest.NewRecorder()
			h.responses(w, httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(`{"model":"m","input":"hi","stream":true}`)))
			var events []map[string]any
			scanner := bufio.NewScanner(strings.NewReader(w.Body.String()))
			for scanner.Scan() {
				line := scanner.Text()
				if !strings.HasPrefix(line, "data: ") {
					continue
				}
				var e map[string]any
				if err := json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &e); err != nil {
					t.Fatal(err)
				}
				events = append(events, e)
			}
			if len(events) != len(tc.types) {
				t.Fatalf("events=%v want %v", events, tc.types)
			}
			for i, e := range events {
				if e["type"] != tc.types[i] || int(e["sequence_number"].(float64)) != i {
					t.Errorf("event %d: %v", i, e)
				}
				if tc.indices[i] >= 0 && int(e["output_index"].(float64)) != tc.indices[i] {
					t.Errorf("index %d: %v", i, e)
				}
			}
			if tc.name == "tool" {
				item := events[1]["item"].(map[string]any)
				if item["call_id"] != "call_1" || item["name"] != "lookup" {
					t.Fatal(item)
				}
				if events[3]["arguments"] != `{"a":1}` {
					t.Fatal(events[3])
				}
			}
			if tc.name == "fail" && events[len(events)-1]["type"] != "response.failed" {
				t.Fatal(fmt.Sprint(events))
			}
		})
	}
}
