package app

import (
	"context"
	"sync"
	"time"

	"flow-router/internal/domain/billing"
	"flow-router/internal/ports"
	"flow-router/internal/views/settings"
)

// paymentPollInterval 订单支付状态轮询间隔。轮询在后台 goroutine 串行执行
// （查询 → 间隔 → 非终态再自续一代），不在 UI 线程睡眠。
const paymentPollInterval = 3 * time.Second

// paymentState 是订阅页支付面板的主线程状态：收银台信息、最新订单快照、
// 轮询代次与进行标记。全部字段只由主线程写；轮询 goroutine 只读 ports
// 并经 publishIf 发布。Gen 单调递增，停止/替换/登出都会推进，
// 迟到的旧代次结果一律丢弃。
type paymentState struct {
	Pending     bool                    // 创建订单 + 发起支付 IO 进行中（面板未打开）
	Checkout    billing.PaymentCheckout // 收银台链接、二维码、过期时刻与服务器时钟
	Order       billing.Order           // 最近一次查询到的订单快照
	Target      billing.PaymentTarget   // 本次支付标的（名称/金额/订单类型）
	Err         string                  // 最近一次查询失败的提示（重试中轮询不清空面板）
	Polling     bool                    // 轮询进行中
	Epoch       uint64                  // 发起支付绑定的会话身份
	Gen         uint64                  // 轮询代次：每次启动/停止递增
	ClockOffset time.Duration           // 服务器时钟减本地时钟（简付 serverTime 校时）
}

// subscriptionPageState 的四个远端叶各自使用 B3 Loaded：每个请求绑定发起时
// 的 sessionEpoch 与自身 gen，任一迟到/重置结果都不能污染其他叶或新账号。
// payment 同属本页，resetPage 一并清零（登出/会话失效停止轮询并关闭面板）。
type subscriptionPageState struct {
	balance Loaded[billing.Balance]
	credits Loaded[billing.CreditSummary]
	plans   Loaded[[]billing.Plan]
	packs   Loaded[[]billing.Pack]
	payment *paymentState
	view    settings.SubscriptionState
}

func (p *subscriptionPageState) resetPage() { *p = subscriptionPageState{} }

func (a *App) enterSubscription() {
	a.loadSubscription()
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
	call := func() error {
		return a.callBound(context.Background(), snapshot, func(ctx context.Context) error {
			var fetchErr error
			data, fetchErr = fetch(ctx)
			return fetchErr
		})
	}
	err := call()
	// 只读目录遇到「不可用」时自动重试一次：瞬时网络抖动或网关短暂不可用
	// 不必让用户手动点重试。等待后会话已切换则放弃，结果也会被 gen 丢弃。
	if err != nil && ports.IsUnavailable(err) && a.subscriptionRetryDelay > 0 && a.sessionCurrent(snapshot.epoch) {
		time.Sleep(a.subscriptionRetryDelay)
		if a.sessionCurrent(snapshot.epoch) {
			err = call()
		}
	}
	return loadResult[T]{epoch: snapshot.epoch, gen: gen, data: data, err: err}
}

// submitRecharge 提交自定义金额充值（仅主线程调用）：本地解析草稿，
// 失败把校验文案写到 RechargeAmountError（不经网络）；通过后复用
// startPayment 全流程（创建订单 → 收银台 → 轮询到账）。草稿只在支付面板
// 成功打开时才清空（见 startPayment 的完成回调）——下单/发起支付失败
// （含会话读取失败）都保留草稿供修改重试。
func (a *App) submitRecharge() {
	if a.phase != PhaseAuthenticated {
		return
	}
	p := &a.subscriptionPage
	if p.payment != nil && p.payment.Pending {
		return
	}
	cents, err := billing.ParseRechargeAmountYuan(p.view.RechargeAmount)
	if err != nil {
		p.view.RechargeAmountError = err.Error()
		return
	}
	// 输入已通过本地校验：旧的校验文案不再对应当前草稿，先行清除。
	p.view.RechargeAmountError = ""
	a.startPayment(billing.ResolveRechargeAmountTarget(cents, "余额充值"))
}

// startPayment 发起一次支付（仅主线程调用）：守卫登录态与并发，随后后台
// 一次 IO 内依次 CreateOrder → CreateOrderPayment（两步都经 callBound 的
// 令牌注入/单飞刷新）。成功后发布面板并启动轮询；业务错误直接展示到页面
// Notice，不打开面板、不自动重试（写操作不重试）。
func (a *App) startPayment(target billing.PaymentTarget) {
	if a.phase != PhaseAuthenticated {
		return
	}
	p := &a.subscriptionPage
	if p.payment != nil && p.payment.Pending {
		return
	}
	// 新一轮支付推进旧轮询代次：旧结果与旧 goroutine 的自续全部失效。
	payment := &paymentState{Pending: true, Target: target, Epoch: a.currentEpoch()}
	if p.payment != nil {
		payment.Gen = p.payment.Gen + 1
	}
	p.payment = payment
	snapshot, ok := a.loadSession()
	if !ok {
		p.payment = nil
		return
	}
	payment.Epoch = snapshot.epoch
	a.async(func() {
		order, checkout, err := a.createPaymentCheckout(snapshot, target)
		a.publishIf(snapshot.epoch, func() {
			// 归属守卫：完成返回时支付可能已被关闭/替换（甚至又发起了新支付），
			// 迟到的失败不得清空新面板、也不得用旧错误覆盖其 Notice。
			if p.payment != payment {
				return
			}
			payment.Pending = false
			if err != nil {
				p.payment = nil
				p.view.Toast.ShowError(ports.ErrorMessage(err))
				return
			}
			// 面板成功打开才清空充值草稿：只限本笔自定义金额充值（档位/加油包/
			// 预设充值卡的支付与输入框无关，不得连带清空用户未提交的草稿）。
			if target.Kind == billing.PaymentTargetRecharge && target.ID == "" {
				p.view.RechargeAmount = ""
				p.view.RechargeAmountError = ""
			}
			payment.Checkout = checkout
			payment.Order = order
			// 按简付要求用 serverTime 校时：过期倒计时与「已过期」判定基于
			// 服务器时钟，本机时钟偏差不影响支付窗口展示。
			if checkout.ServerTime > 0 {
				payment.ClockOffset = time.Unix(checkout.ServerTime, 0).Sub(a.now())
			}
			payment.Polling = true
			payment.Gen++
			a.pollPayment(payment)
		})
	})
}

// createPaymentCheckout 在后台一次 IO 内创建订单并发起支付；失败原样返回
// 错误（不区分步序，业务错误文案由网关下发）。自定义金额充值标的不绑定
// packId（ID 为空），按契约传 amountCents 走自定义金额路径。
func (a *App) createPaymentCheckout(snapshot sessionSnapshot, target billing.PaymentTarget) (billing.Order, billing.PaymentCheckout, error) {
	input := billing.CreateOrderInput{OrderType: target.OrderType}
	switch target.Kind {
	case billing.PaymentTargetPlan:
		input.PlanID = target.ID
	case billing.PaymentTargetRecharge:
		if target.ID == "" {
			input.AmountCents = target.AmountCents
		} else {
			input.PackID = target.ID
		}
	default:
		input.PackID = target.ID
	}
	var order billing.Order
	err := a.callBound(context.Background(), snapshot, func(ctx context.Context) error {
		var callErr error
		order, callErr = a.gateway.CreateOrder(ctx, input)
		return callErr
	})
	if err != nil {
		return billing.Order{}, billing.PaymentCheckout{}, err
	}
	var checkout billing.PaymentCheckout
	err = a.callBound(context.Background(), snapshot, func(ctx context.Context) error {
		var callErr error
		checkout, callErr = a.gateway.CreateOrderPayment(ctx, order.OrderID)
		return callErr
	})
	if err != nil {
		return order, billing.PaymentCheckout{}, err
	}
	return order, checkout, nil
}

// pollPayment 执行一代轮询：后台查询订单（callBound 注入令牌/单飞刷新，
// 绑定发起支付的会话身份），间隔 paymentPollDelay 后经 publishIf 复核
// 代次与面板归属落槽；非终态由主线程自续下一代，终态停止 —— 已支付
// 刷新四叶并提示到账，其余终态面板展示状态文案。查询失败（含网络抖动）
// 记录到面板并继续轮询，不视为终态；登出/离页/关闭/替换推进代次或更换
// 会话后结果丢弃，轮询链随之终结。
func (a *App) pollPayment(payment *paymentState) {
	gen := payment.Gen
	a.async(func() {
		var order billing.Order
		err := a.callBound(context.Background(), sessionSnapshot{epoch: payment.Epoch}, func(ctx context.Context) error {
			var callErr error
			order, callErr = a.gateway.Order(ctx, payment.Checkout.OrderID)
			return callErr
		})
		time.Sleep(a.paymentPollDelay)
		a.publishIf(payment.Epoch, func() {
			p := &a.subscriptionPage
			if p.payment != payment || payment.Gen != gen || !payment.Polling {
				return
			}
			if err == nil {
				payment.Order = order
				payment.Err = ""
				// 过期判定用服务器校时（serverTime 对齐本地时钟偏差）。
				_, terminal := billing.PaymentTerminal(paymentDisplayOrder(payment), paymentServerNow(a, payment))
				if terminal {
					payment.Polling = false
					payment.Gen++
					if order.PayStatus == billing.PayStatusPaid {
						// 先刷新四叶（会清空旧 Notice）再写到账提示，避免被覆盖。
						a.loadSubscription()
						p.view.Toast.Show("支付成功，权益已到账。")
					}
					// 其他终态（失败/关闭/过期）的文案由面板 Status 展示，
					// 不写 Err —— Err 仅表示轮询查询失败（重试中）。
					return
				}
			} else {
				payment.Err = ports.ErrorMessage(err)
			}
			a.pollPayment(payment)
		})
	})
}

// closePayment 停止轮询并关闭支付面板（推进代次使在途结果失效）。
func (a *App) closePayment() {
	p := &a.subscriptionPage
	if p.payment == nil {
		return
	}
	payment := p.payment
	payment.Polling = false
	payment.Gen++
	p.payment = nil
}

// copyPaymentURL 复制收银台链接到系统剪贴板。
func (a *App) copyPaymentURL() {
	payment := a.subscriptionPage.payment
	if payment == nil || payment.Checkout.PayURL == "" {
		return
	}
	if err := a.system.WriteClipboard(payment.Checkout.PayURL); err == nil {
		a.subscriptionPage.view.Toast.Show("收银台链接已复制到剪贴板。")
	}
}

// openPaymentURL 用系统默认浏览器打开收银台链接。
func (a *App) openPaymentURL() {
	payment := a.subscriptionPage.payment
	if payment == nil || payment.Checkout.PayURL == "" {
		return
	}
	if err := a.system.OpenExternal(payment.Checkout.PayURL); err == nil {
		a.subscriptionPage.view.Toast.Show("已在默认浏览器打开收银台。")
	}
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
	model.HasData = model.BalanceReady && model.CreditsReady
	// 页面级错误只看余额与周期积分（会员区的前提）；方案/加油包目录各自
	// 独立渲染、独立报错，一个目录失败不再让整页只剩错误态。
	model.Err = subscriptionLeafErr("余额", p.balance.Err())
	if model.Err == nil {
		model.Err = subscriptionLeafErr("周期积分", p.credits.Err())
	}
	model.PlansErr = subscriptionLeafErr("方案目录", p.plans.Err())
	model.PacksErr = subscriptionLeafErr("加油包目录", p.packs.Err())
	if p.payment != nil {
		model.Payment = &settings.PaymentModel{
			Pending:     p.payment.Pending,
			TargetName:  p.payment.Target.Name,
			AmountCents: p.payment.Target.AmountCents,
			OrderID:     p.payment.Checkout.OrderID,
			PayURL:      p.payment.Checkout.PayURL,
			QrcodeURL:   p.payment.Checkout.PayQrcodeURL,
			PayExpireAt: p.payment.Checkout.PayExpireAt,
			Status:      billing.PaymentStatusText(paymentDisplayOrder(p.payment), paymentServerNow(a, p.payment)),
			Polling:     p.payment.Polling,
			Err:         p.payment.Err,
			ClockOffset: p.payment.ClockOffset,
		}
	}
	return model
}

// paymentServerNow 支付面板口径的当前时刻：本地时钟 + 服务器时钟偏移
// （发起支付时按 checkout.ServerTime 校时）。过期时刻是网关按服务器时钟
// 下发的，倒计时与过期判定必须用同一时钟，否则本机偏差会错报支付窗口。
func paymentServerNow(a *App, payment *paymentState) time.Time {
	return a.now().Add(payment.ClockOffset)
}

// paymentDisplayOrder 供状态文案判定：优先最新查询快照，支付尚未开始时
// 退回收银台信息（过期时刻始终用收银台口径，轮询未覆盖）。
func paymentDisplayOrder(payment *paymentState) billing.Order {
	order := payment.Order
	order.PayExpireAt = payment.Checkout.PayExpireAt
	return order
}

// subscriptionLeafErr 目录级错误：文案为「<名称>加载失败：<文案>」，并通过
// Unwrap 保留底层网关错误，供视图提取技术细节（ports.ErrorDetail）。
func subscriptionLeafErr(name string, err error) error {
	if err == nil {
		return nil
	}
	return subscriptionLeafError{name: name, err: err}
}

type subscriptionLeafError struct {
	name string
	err  error
}

func (e subscriptionLeafError) Error() string {
	return e.name + "加载失败：" + ports.ErrorMessage(e.err)
}

func (e subscriptionLeafError) Unwrap() error { return e.err }

func (a *App) subscriptionActions() settings.SubscriptionActions {
	return settings.SubscriptionActions{
		Refresh:        a.loadSubscription,
		Retry:          a.loadSubscription,
		Pay:            a.startPayment,
		SubmitRecharge: a.submitRecharge,
		CopyPayURL:     a.copyPaymentURL,
		OpenPayURL:     a.openPaymentURL,
		ClosePayment:   a.closePayment,
	}
}
