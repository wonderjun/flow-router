package app

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"flow-router/internal/domain/billing"
	"flow-router/internal/ports"
)

// TestSubscriptionCatalogRetriesOnceOnUnavailable 只读目录叶遇到不可用错误时
// 自动重试一次：第一次失败、第二次成功则目录就绪，且只多发起一次请求。
func TestSubscriptionCatalogRetriesOnceOnUnavailable(t *testing.T) {
	h := newHarness(t)
	h.a.router.Transition = ui.TransitionNone
	balance, credits, plans, packs := b5SubscriptionData()
	packCalls := 0
	h.gw.BalanceFunc = func(context.Context) (billing.Balance, error) { return balance, nil }
	h.gw.CreditsFunc = func(context.Context) (billing.CreditSummary, error) { return credits, nil }
	h.gw.PlansFunc = func(context.Context) ([]billing.Plan, error) { return plans, nil }
	h.gw.PacksFunc = func(context.Context) ([]billing.Pack, error) {
		packCalls++
		if packCalls == 1 {
			return nil, ports.NewUnavailableError(errors.New("synthetic blip"))
		}
		return packs, nil
	}
	h.a.subscriptionRetryDelay = time.Millisecond
	h.startAuthenticated()
	h.a.navigate(RouteSubscription)
	h.runAll()
	model := h.a.subscriptionModel()
	if !model.PacksReady || model.PacksErr != nil || packCalls != 2 {
		t.Fatalf("packs leaf must recover after one retry: ready=%v err=%v calls=%d", model.PacksReady, model.PacksErr, packCalls)
	}
	for _, text := range []string{"积分加油包", "加油包 100"} {
		if !h.tt.HasText(text) {
			t.Fatalf("recovered packs catalog missing %q: %q", text, h.tt.Texts())
		}
	}
}

// TestSubscriptionCatalogDoesNotRetryBusinessErrors 业务拒绝不重试：只对
// 不可用错误重试，避免把网关的正常拒绝放大成重复请求。
func TestSubscriptionCatalogDoesNotRetryBusinessErrors(t *testing.T) {
	h := newHarness(t)
	h.a.router.Transition = ui.TransitionNone
	balance, credits, plans, _ := b5SubscriptionData()
	packCalls := 0
	h.gw.BalanceFunc = func(context.Context) (billing.Balance, error) { return balance, nil }
	h.gw.CreditsFunc = func(context.Context) (billing.CreditSummary, error) { return credits, nil }
	h.gw.PlansFunc = func(context.Context) ([]billing.Plan, error) { return plans, nil }
	h.gw.PacksFunc = func(context.Context) ([]billing.Pack, error) {
		packCalls++
		return nil, ports.NewBusinessError(3001, "目录维护中", "")
	}
	h.a.subscriptionRetryDelay = time.Millisecond
	h.startAuthenticated()
	h.a.navigate(RouteSubscription)
	h.runAll()
	model := h.a.subscriptionModel()
	if packCalls != 1 || model.PacksReady || model.PacksErr == nil {
		t.Fatalf("business error must not retry: calls=%d ready=%v err=%v", packCalls, model.PacksReady, model.PacksErr)
	}
	if !h.tt.HasText("目录维护中") {
		t.Fatalf("business message must be shown: %q", h.tt.Texts())
	}
}
