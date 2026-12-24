package app

import (
	"context"
	"fmt"
	"sync"

	"flow-router/internal/domain/billing"
	"flow-router/internal/ports"
	"flow-router/internal/views/settings"
)

// subscriptionPageState 的四个远端叶各自使用 B3 Loaded：每个请求绑定发起时
// 的 sessionEpoch 与自身 gen，任一迟到/重置结果都不能污染其他叶或新账号。
type subscriptionPageState struct {
	balance Loaded[billing.Balance]
	credits Loaded[billing.CreditSummary]
	plans   Loaded[[]billing.Plan]
	packs   Loaded[[]billing.Pack]
	view    settings.SubscriptionState
}

func (p *subscriptionPageState) resetPage() { *p = subscriptionPageState{} }

func (a *App) enterSubscription() {
	if a.subscriptionLoading() {
		return
	}
	for _, idle := range []bool{
		a.subscriptionPage.balance.Status() == StatusIdle,
		a.subscriptionPage.credits.Status() == StatusIdle,
		a.subscriptionPage.plans.Status() == StatusIdle,
		a.subscriptionPage.packs.Status() == StatusIdle,
	} {
		if idle {
			a.loadSubscription()
			return
		}
	}
}

func (a *App) subscriptionLoading() bool {
	p := &a.subscriptionPage
	return p.balance.Status() == StatusLoading || p.credits.Status() == StatusLoading ||
		p.plans.Status() == StatusLoading || p.packs.Status() == StatusLoading
}

// loadSubscription 发起一次四叶刷新。与逐叶 Load 的不同点：一次用户刷新
// 只产生一次可见完成发布 —— 四个叶请求在同一后台任务内并行执行（每个叶仍
// 由 callBound 负责令牌注入/单飞刷新/最多一次重试），全部到位后一次性发布；
// 逐叶错误、失败保留旧数据、epoch/gen 过期丢弃与逐叶 Load 完全相同。
func (a *App) loadSubscription() {
	if a.phase != PhaseAuthenticated || a.subscriptionLoading() {
		return
	}
	p := &a.subscriptionPage
	p.view.Notice = ""
	balanceGen, snapshot := beginLoad(a, &p.balance)
	creditsGen, _ := beginLoad(a, &p.credits)
	plansGen, _ := beginLoad(a, &p.plans)
	packsGen, _ := beginLoad(a, &p.packs)
	a.async(func() {
		var balanceResult loadResult[billing.Balance]
		var creditsResult loadResult[billing.CreditSummary]
		var plansResult loadResult[[]billing.Plan]
		var packsResult loadResult[[]billing.Pack]
		var wg sync.WaitGroup
		wg.Add(4)
		go func() {
			defer wg.Done()
			balanceResult = subscriptionLeafFetch[billing.Balance](a, snapshot, balanceGen, func(ctx context.Context) (billing.Balance, error) {
				return a.gateway.Balance(ctx)
			})
		}()
		go func() {
			defer wg.Done()
			creditsResult = subscriptionLeafFetch[billing.CreditSummary](a, snapshot, creditsGen, func(ctx context.Context) (billing.CreditSummary, error) {
				return a.gateway.Credits(ctx)
			})
		}()
		go func() {
			defer wg.Done()
			plansResult = subscriptionLeafFetch[[]billing.Plan](a, snapshot, plansGen, func(ctx context.Context) ([]billing.Plan, error) {
				return a.gateway.Plans(ctx)
			})
		}()
		go func() {
			defer wg.Done()
			packsResult = subscriptionLeafFetch[[]billing.Pack](a, snapshot, packsGen, func(ctx context.Context) ([]billing.Pack, error) {
				return a.gateway.Packs(ctx)
			})
		}()
		wg.Wait()
		a.publish(func() {
			slotOf[billing.Balance]{app: a, st: &p.balance}.apply(balanceResult)
			slotOf[billing.CreditSummary]{app: a, st: &p.credits}.apply(creditsResult)
			slotOf[[]billing.Plan]{app: a, st: &p.plans}.apply(plansResult)
			slotOf[[]billing.Pack]{app: a, st: &p.packs}.apply(packsResult)
		})
	})
}

// subscriptionLeafFetch 在后台 goroutine 中执行单个叶请求，只返回待落槽的
// 结果；语义与 Load 的 fetch 段一致，主线程唯一的落槽点是一次合并发布。
func subscriptionLeafFetch[T any](a *App, snapshot sessionSnapshot, gen uint64, fetch func(context.Context) (T, error)) loadResult[T] {
	var data T
	err := a.callBound(context.Background(), snapshot, func(ctx context.Context) error {
		var fetchErr error
		data, fetchErr = fetch(ctx)
		return fetchErr
	})
	return loadResult[T]{epoch: snapshot.epoch, gen: gen, data: data, err: err}
}

func (a *App) paymentUnavailable() {
	a.subscriptionPage.view.Notice = "支付即将开放，当前不会创建订单或改变订阅。"
}

func (a *App) subscriptionModel() settings.SubscriptionModel {
	p := &a.subscriptionPage
	model := settings.SubscriptionModel{
		Balance:      p.balance.Data(),
		Credits:      p.credits.Data(),
		Plans:        p.plans.Data(),
		Packs:        p.packs.Data(),
		Loading:      a.subscriptionLoading(),
		BalanceReady: p.balance.HasData(),
		CreditsReady: p.credits.HasData(),
		PlansReady:   p.plans.HasData(),
		PacksReady:   p.packs.HasData(),
	}
	model.HasData = model.BalanceReady && model.CreditsReady && model.PlansReady && model.PacksReady
	model.Err = subscriptionLeafError("余额", p.balance.Err())
	if model.Err == nil {
		model.Err = subscriptionLeafError("周期积分", p.credits.Err())
	}
	if model.Err == nil {
		model.Err = subscriptionLeafError("方案目录", p.plans.Err())
	}
	if model.Err == nil {
		model.Err = subscriptionLeafError("加油包目录", p.packs.Err())
	}
	return model
}

func subscriptionLeafError(name string, err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("%s加载失败：%s", name, ports.ErrorMessage(err))
}

func (a *App) subscriptionActions() settings.SubscriptionActions {
	return settings.SubscriptionActions{
		Refresh: a.loadSubscription,
		Retry:   a.loadSubscription,
		Pay:     a.paymentUnavailable,
	}
}
