package fake

import (
	"context"
	"math"
	"strconv"
	"strings"
	"time"

	"flow-router/internal/domain/billing"
)

// 支付演示契约：创建订单立即返回待支付；发起支付后给出假收银台/二维码链接，
// 过期时刻为当前时刻 +15 分钟；查询订单第一次返回待支付、第二次起返回已支付
// 并在同一时刻做幂等结算（订阅/积分真实落到账户），便于演示到账。
// 链接均为 pay.example.test 测试域名，不代表真实收银台。

// orderRow 订单行（内存演示）。
type orderRow struct {
	order       billing.Order
	credits     string // 自定义金额充值的积分快照（预设路径为空，结算回退目录）
	queryCount  int    // Order 查询次数（驱动 pending → paid 演示状态机）
	payAttempts int    // 发起支付次数
	settled     bool   // 已按订单发放权益/积分（防重复到账）
}

// CreateOrder 创建支付订单（POST /api/v1/billing/order）。金额取目录价：
// 订阅类按 planId 查档位目录，加油包/余额充值按 packId 查积分包目录。
// 余额充值（5）传 amountCents > 0 时为自定义金额订单：packId 可不传，
// 金额即订单金额，积分按最低价在售充值条目的费率在创建时换算并快照到订单行。
func (g *Gateway) CreateOrder(ctx context.Context, in billing.CreateOrderInput) (billing.Order, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if _, err := g.userLocked(ctx); err != nil {
		return billing.Order{}, err
	}
	order := billing.Order{
		OrderID:    g.nextID("order"),
		OrderType:  in.OrderType,
		PayStatus:  billing.PayStatusPending,
		PayChannel: "jianpay",
		CreatedAt:  g.currentTime(),
	}
	row := &orderRow{order: order}
	switch in.OrderType {
	case billing.OrderTypeNew, billing.OrderTypeRenew, billing.OrderTypeUpgrade:
		plan, err := g.planLocked(in.PlanID)
		if err != nil {
			return billing.Order{}, err
		}
		order.PlanID = in.PlanID
		order.AmountCents = plan.PriceCents
	case billing.OrderTypePack, billing.OrderTypeRecharge:
		if in.OrderType == billing.OrderTypeRecharge && in.AmountCents > 0 {
			// 自定义金额以整数元下单（amountCents 必须整百），越界/非整百同为 3037。
			if in.AmountCents%100 != 0 || in.AmountCents < billing.RechargeMinAmountCents || in.AmountCents > billing.RechargeMaxAmountCents {
				return billing.Order{}, errBusiness(codeRechargeAmount, "充值金额非法，最低 10 元")
			}
			rate, err := g.rechargeRateLocked()
			if err != nil {
				return billing.Order{}, err
			}
			order.AmountCents = in.AmountCents
			row.credits = rechargeCreditsText(in.AmountCents, rate)
			break
		}
		pack, err := g.packLocked(in.PackID)
		if err != nil {
			return billing.Order{}, err
		}
		order.PackID = in.PackID
		order.AmountCents = pack.PriceCents
	default:
		return billing.Order{}, errBusiness(codeParamInvalid, "订单类型非法")
	}
	row.order = order
	g.orders[order.OrderID] = row
	return order, nil
}

// rechargeRateLocked 最低价在售充值条目（费率换算基准，与视图预览一致）。
// 须持锁调用；目录缺在售充值条目时为 1004 业务错误（订单理论上只在费率
// 目录存在时创建，此处 fail-closed 拒绝）。
func (g *Gateway) rechargeRateLocked() (billing.Pack, error) {
	rate, ok := billing.CheapestRechargePack(g.packs)
	if !ok {
		return billing.Pack{}, errBusiness(codeNotFound, "充值费率目录缺失")
	}
	return rate, nil
}

// rechargeCreditsText 按费率条目把自定义金额（分）换算为积分文本（最多保留
// 四位小数取整消除浮点尾差；与页面预览的费率一致，预览另按两位小数展示）。
func rechargeCreditsText(cents int64, rate billing.Pack) string {
	value := creditsValue(rate.Credits)
	if value <= 0 || rate.PriceCents <= 0 {
		return "0"
	}
	credits := float64(cents) / float64(rate.PriceCents) * value
	credits = math.Round(credits*10000) / 10000
	return strconv.FormatFloat(credits, 'f', -1, 64)
}

// CreateOrderPayment 发起支付（POST /api/v1/billing/order/{orderId}/pay）：
// 返回假收银台链接、假二维码地址与过期时刻（当前 +15 分钟）。
func (g *Gateway) CreateOrderPayment(ctx context.Context, orderID string) (billing.PaymentCheckout, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if _, err := g.userLocked(ctx); err != nil {
		return billing.PaymentCheckout{}, err
	}
	row, err := g.orderLocked(orderID)
	if err != nil {
		return billing.PaymentCheckout{}, err
	}
	if row.order.PayStatus != billing.PayStatusPending {
		return billing.PaymentCheckout{}, errBusiness(codeOrderNotPayable, "订单不可支付")
	}
	row.payAttempts++
	expireAt := g.currentTime().Add(15 * time.Minute)
	return billing.PaymentCheckout{
		OrderID:      row.order.OrderID,
		OrderType:    row.order.OrderType,
		AmountCents:  row.order.AmountCents,
		PayURL:       "https://pay.example.test/cashier/" + row.order.OrderID,
		PayQrcodeURL: "https://pay.example.test/qrcode/" + row.order.OrderID + ".png",
		PayExpireAt:  expireAt,
		ServerTime:   g.currentTime().Unix(),
	}, nil
}

// Order 查询订单（GET /api/v1/billing/order/{orderId}）：第一次查询返回
// 待支付，第二次起返回已支付（演示到账）并在首次置 paid 的同一时刻结算：
// 订阅类写入/替换当前订阅并发放周期积分，加油包/余额充值发放对应积分；
// 结算幂等（settled 标记），重复查询不会重复发放。
func (g *Gateway) Order(ctx context.Context, orderID string) (billing.Order, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	acc, err := g.userLocked(ctx)
	if err != nil {
		return billing.Order{}, err
	}
	row, err := g.orderLocked(orderID)
	if err != nil {
		return billing.Order{}, err
	}
	row.queryCount++
	if row.queryCount >= 2 && row.order.PayStatus == billing.PayStatusPending {
		row.order.PayStatus = billing.PayStatusPaid
		row.order.PaidAt = ptrTime(g.currentTime())
	}
	if row.order.PayStatus == billing.PayStatusPaid && !row.settled {
		g.settleOrderLocked(acc, row)
	}
	return row.order, nil
}

// settleOrderLocked 订单到账结算（幂等）。须持锁调用。
// 订阅类演示口径：新购/续费/升级统一替换当前订阅为一个月新周期 —
// 订阅开始于结算时刻，上一周期的 subscription_cycle 批次随之作废；
// 加油包积分锚定订阅到期，余额充值积分永不过期。
func (g *Gateway) settleOrderLocked(acc *account, row *orderRow) {
	now := g.currentTime()
	switch row.order.OrderType {
	case billing.OrderTypeNew, billing.OrderTypeRenew, billing.OrderTypeUpgrade:
		plan, err := g.planLocked(row.order.PlanID)
		if err != nil {
			return // 目录被下架等异常：不结算（演示环境，订单理论上只在目录价存在时创建）
		}
		startAt := now
		expireAt := now.AddDate(0, 1, 0).Truncate(time.Second)
		acc.subscription = &subRow{
			subID:    g.nextID("sub"),
			planID:   plan.PlanID,
			planCode: plan.PlanCode,
			planName: plan.PlanName,
			startAt:  startAt,
			expireAt: expireAt,
		}
		// 上周期 subscription_cycle 批次作废（升级到 11 月底前的部分额度
		// 不结转 —— 演示口径取整周期替换，cycleCredits 重置为新周期发放额）。
		kept := acc.grants[:0]
		for _, grant := range acc.grants {
			if grant.SourceType != "subscription_cycle" {
				kept = append(kept, grant)
			}
		}
		acc.grants = kept
		credits := creditsValue(plan.CreditsPerCycle)
		acc.cycleCredits = credits
		acc.lifetimeGranted += credits
		acc.grants = append(acc.grants, billing.Grant{
			GrantID:          g.nextID("grant"),
			SourceType:       "subscription_cycle",
			CreditsGranted:   plan.CreditsPerCycle,
			CreditsRemaining: plan.CreditsPerCycle,
			GrantedAt:        startAt,
			ExpireAt:         &expireAt,
		})
	case billing.OrderTypePack:
		pack, err := g.packLocked(row.order.PackID)
		if err != nil {
			return
		}
		var expireAt *time.Time
		if acc.subscription != nil {
			expire := acc.subscription.expireAt
			expireAt = &expire
		}
		credits := creditsValue(pack.Credits)
		acc.lifetimeGranted += credits
		acc.grants = append(acc.grants, billing.Grant{
			GrantID:          g.nextID("grant"),
			SourceType:       "pack_purchase",
			CreditsGranted:   pack.Credits,
			CreditsRemaining: pack.Credits,
			GrantedAt:        now,
			ExpireAt:         expireAt,
		})
	case billing.OrderTypeRecharge:
		// 自定义金额订单在创建时把积分快照到订单行（费率后续调整不影响已下单）；
		// 预设 packId 路径沿用目录积分。
		credits := row.credits
		if credits == "" {
			pack, err := g.packLocked(row.order.PackID)
			if err != nil {
				return
			}
			credits = pack.Credits
		}
		granted := creditsValue(credits)
		acc.lifetimeGranted += granted
		acc.grants = append(acc.grants, billing.Grant{
			GrantID:          g.nextID("grant"),
			SourceType:       "balance_recharge",
			CreditsGranted:   credits,
			CreditsRemaining: credits,
			GrantedAt:        now,
		})
	}
	row.settled = true
}

// creditsValue 十进制字符串积分转数值；非法输入按 0（目录由种子控制，不会走到）。
func creditsValue(raw string) float64 {
	v, err := strconv.ParseFloat(strings.TrimSpace(raw), 64)
	if err != nil {
		return 0
	}
	return v
}

// planLocked 按 planId 查档位目录。须持锁调用。
func (g *Gateway) planLocked(planID string) (billing.Plan, error) {
	for _, plan := range g.plans {
		if plan.PlanID == planID && plan.Status == "active" {
			return plan, nil
		}
	}
	return billing.Plan{}, errBusiness(codeNotFound, "订阅档位不存在")
}

// packLocked 按 packId 查积分包目录。须持锁调用。
func (g *Gateway) packLocked(packID string) (billing.Pack, error) {
	for _, pack := range g.packs {
		if pack.PackID == packID && pack.Status == "active" {
			return pack, nil
		}
	}
	return billing.Pack{}, errBusiness(codeNotFound, "积分包不存在")
}

// orderLocked 按 orderId 查订单。须持锁调用。
func (g *Gateway) orderLocked(orderID string) (*orderRow, error) {
	if strings.TrimSpace(orderID) == "" {
		return nil, errBusiness(codeParamInvalid, "订单号不能为空")
	}
	row, ok := g.orders[orderID]
	if !ok {
		return nil, errBusiness(codeNotFound, "订单不存在")
	}
	return row, nil
}

func ptrTime(t time.Time) *time.Time { return &t }
