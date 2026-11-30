package runtime

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"wild-work3/main/protocol/jsonl"
)

func TestRefreshOnce(t *testing.T) {
	m := New(t.TempDir(), t.TempDir())
	started, release := make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	want := errors.New("upstream failed")
	fn := func() (jsonl.Msg, error) { calls.Add(1); close(started); <-release; return jsonl.Msg{}, want }
	var wg sync.WaitGroup
	wg.Add(1)
	go func() { defer wg.Done(); _, _ = m.refreshOnce(context.Background(), "plugin\x00uid", fn) }()
	<-started
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := m.refreshOnce(context.Background(), "plugin\x00uid", fn)
			if !errors.Is(err, want) {
				t.Errorf("shared error: %v", err)
			}
		}()
	}
	// A different credential must not wait for the first one.
	other := make(chan struct{})
	go func() {
		_, _ = m.refreshOnce(context.Background(), "plugin\x00other", func() (jsonl.Msg, error) { return jsonl.Msg{}, nil })
		close(other)
	}()
	select {
	case <-other:
	case <-time.After(time.Second):
		t.Fatal("different account blocked")
	}
	// Allow waiters to enter before releasing the leader.
	time.Sleep(30 * time.Millisecond)
	close(release)
	wg.Wait()
	if calls.Load() != 1 {
		t.Fatalf("refreshes = %d, want 1", calls.Load())
	}
}

func TestRefreshWaitCancellationAndPanic(t *testing.T) {
	m := New(t.TempDir(), t.TempDir())
	started, release := make(chan struct{}), make(chan struct{})
	done := make(chan error, 1)
	go func() {
		_, err := m.refreshOnce(context.Background(), "a", func() (jsonl.Msg, error) { close(started); <-release; panic("boom") })
		done <- err
	}()
	<-started
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := m.refreshOnce(ctx, "a", func() (jsonl.Msg, error) { t.Error("waiter ran"); return jsonl.Msg{}, nil })
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("cancel: %v", err)
	}
	close(release)
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("panic not reported")
		}
	case <-time.After(time.Second):
		t.Fatal("panic stranded flight")
	}
	_, err = m.refreshOnce(context.Background(), "a", func() (jsonl.Msg, error) { return jsonl.Msg{}, nil })
	if err != nil {
		t.Fatalf("flight not cleaned: %v", err)
	}
}
