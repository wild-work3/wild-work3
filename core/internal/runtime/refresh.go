package runtime

import (
	"context"
	"fmt"

	"wild-work3/main/protocol/jsonl"
)

// refreshFlight coordinates only overlapping calls in this core process. Plugin credential
// files are scoped by plugin ID, not channel instance; the remote UID is the file stem.
type refreshFlight struct {
	done chan struct{}
	msg  jsonl.Msg
	err  error
}

func (m *Manager) controlCall(ctx context.Context, group, pluginID, method string, params any) (jsonl.Msg, error) {
	if method != "accounts.refresh" {
		return m.call(ctx, group, pluginID, method, params, nil)
	}
	p, ok := params.(map[string]any)
	if !ok {
		return m.call(ctx, group, pluginID, method, params, nil)
	}
	uid, ok := p["uid"].(string)
	if !ok || uid == "" {
		return m.call(ctx, group, pluginID, method, params, nil)
	}
	key := pluginID + "\x00" + uid
	return m.refreshOnce(ctx, key, func() (jsonl.Msg, error) {
		return m.call(ctx, group, pluginID, method, params, nil)
	})
}

func (m *Manager) refreshOnce(ctx context.Context, key string, fn func() (jsonl.Msg, error)) (msg jsonl.Msg, err error) {
	m.mu.Lock()
	if f := m.refresh[key]; f != nil {
		m.mu.Unlock()
		select {
		case <-f.done:
			return f.msg, f.err
		case <-ctx.Done():
			return jsonl.Msg{}, ctx.Err()
		}
	}
	f := &refreshFlight{done: make(chan struct{})}
	m.refresh[key] = f
	m.mu.Unlock()
	defer func() {
		if v := recover(); v != nil {
			err = fmt.Errorf("refresh panic: %v", v)
		}
		m.mu.Lock()
		f.msg, f.err = msg, err
		delete(m.refresh, key)
		close(f.done)
		m.mu.Unlock()
	}()
	return fn()
}
