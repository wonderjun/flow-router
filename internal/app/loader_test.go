package app

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestLoadedFailurePreservesLastSuccessAndRetryClearsError(t *testing.T) {
	h := newHarness(t)
	h.startAuthenticated()
	st := &Loaded[string]{}
	h.a.track(st)
	Load(h.a, st, func(context.Context) (string, error) { return "old", nil })
	h.runAll()
	if st.Data() != "old" || !st.HasData() {
		t.Fatalf("initial load = %+v", st)
	}

	Load(h.a, st, func(context.Context) (string, error) { return "partial", errors.New("failed") })
	h.runAll()
	if st.Status() != StatusError || st.Data() != "old" || !st.HasData() {
		t.Fatalf("failure overwrote last success: %+v", st)
	}

	Load(h.a, st, func(context.Context) (string, error) { return "new", nil })
	if st.Status() != StatusLoading || st.Err() != nil || st.Data() != "old" || !st.HasData() {
		t.Fatalf("retry did not preserve success/clear error: %+v", st)
	}
	h.runAll()
	if st.Status() != StatusReady || st.Data() != "new" {
		t.Fatalf("retry result = %+v", st)
	}
}

func TestCompositeLoadSeparatesTaskAndLeafBudgets(t *testing.T) {
	h := newHarness(t)
	h.a.phase = PhaseAuthenticated
	h.a.storeTokens(h.tokens)
	st := &Loaded[string]{}
	h.a.track(st)
	type leafBudget struct {
		ctx      context.Context
		deadline time.Time
		started  time.Time
	}
	var taskCtx context.Context
	var leaves []leafBudget
	before := time.Now()
	loadComposite(h.a, st, compositeLoadTimeout, func(ctx context.Context, call loadCall) (string, error) {
		taskCtx = ctx
		for range 3 {
			started := time.Now()
			err := call(ctx, func(leaf context.Context) error {
				deadline, ok := leaf.Deadline()
				if !ok {
					t.Fatal("叶请求缺少 deadline")
				}
				leaves = append(leaves, leafBudget{ctx: leaf, deadline: deadline, started: started})
				return nil
			})
			if err != nil {
				return "", err
			}
		}
		shortCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		wantDeadline, _ := shortCtx.Deadline()
		if err := call(shortCtx, func(leaf context.Context) error {
			gotDeadline, ok := leaf.Deadline()
			if !ok || !gotDeadline.Equal(wantDeadline) {
				t.Fatalf("显式上游期限未优先: got=%v want=%v", gotDeadline, wantDeadline)
			}
			return nil
		}); err != nil {
			return "", err
		}
		return "ok", nil
	})
	after := time.Now()
	h.runAll()

	taskDeadline, ok := taskCtx.Deadline()
	if !ok || taskDeadline.Before(before.Add(compositeLoadTimeout)) || taskDeadline.After(after.Add(compositeLoadTimeout)) {
		t.Fatalf("整体预算 deadline=%v before=%v after=%v", taskDeadline, before, after)
	}
	if len(leaves) != 3 || st.Status() != StatusReady || st.Data() != "ok" {
		t.Fatalf("leaves=%d status=%v data=%q", len(leaves), st.Status(), st.Data())
	}
	for i, leaf := range leaves {
		if leaf.ctx == taskCtx || (i > 0 && leaf.ctx == leaves[i-1].ctx) {
			t.Fatalf("叶请求复用了 context[%d]", i)
		}
		if leaf.deadline.After(taskDeadline) || leaf.deadline.After(time.Now().Add(portCallTimeout)) {
			t.Fatalf("叶请求预算[%d] 越界: %v", i, leaf.deadline)
		}
		if leaf.deadline.Before(leaf.started.Add(portCallTimeout)) {
			t.Fatalf("叶请求预算[%d] 小于单次上限: %v", i, leaf.deadline)
		}
	}
}

func TestCompositeLoadTimeoutDoesNotPublishPartialData(t *testing.T) {
	h := newHarness(t)
	h.a.phase = PhaseAuthenticated
	h.a.storeTokens(h.tokens)
	st := &Loaded[string]{}
	h.a.track(st)
	loadComposite(h.a, st, time.Nanosecond, func(ctx context.Context, _ loadCall) (string, error) {
		<-ctx.Done()
		return "partial", nil // 即使执行体迟回成功，整体期限也必须优先。
	})
	h.runAll()
	if st.Status() != StatusError || !errors.Is(st.Err(), context.DeadlineExceeded) || st.HasData() || st.Data() != "" {
		t.Fatalf("timeout published partial data: status=%v hasData=%v data=%q err=%v", st.Status(), st.HasData(), st.Data(), st.Err())
	}
}
