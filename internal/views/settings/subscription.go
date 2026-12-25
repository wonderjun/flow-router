package settings

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/netimage"

	"flow-router/internal/domain/billing"
	"flow-router/internal/domain/member"
	"flow-router/internal/ports"
	"flow-router/internal/views/kit"
)

// BuildSubscription 构建订阅管理页。页面自身滚动；方案/加油包 CTA 经域内
// 纯函数决议支付标的后调 actions.Pay 发起真实支付（创建订单 → 收银台 →
// 轮询到账）；加油包权限来自 entitlement，余额充值对任何登录用户开放。
func BuildSubscription(c *ui.Context, model SubscriptionModel, state *SubscriptionState, actions SubscriptionActions, now time.Time) {
	ui.Scroll(c.Key("subscription-scroll")).Fill().MinWidth(0).TrackScroll(&state.Scroll).Children(func() {
		ui.Column(c).FillWidth().MinWidth(0).Gap(16).Children(func() {
			kit.PageHeader(c, "订阅管理", "", func() {
				kit.RefreshButton(c, "刷新", model.Loading, actions.Refresh)
			})
			kit.ConsumeToast(c, "subscription-toast", &state.Toast)
			buildSubscriptionStatus(c, model, actions)
			if model.HasData {
				content := ProjectSubscription(model, now)
				buildMembership(c, model, content)
				if model.Payment != nil {
					buildPaymentPanel(c, model.Payment, actions, now)
				}
				buildPlanCatalog(c, content, model, actions)
				buildPackCatalog(c, content, model, state, actions)
			}
		})
	})
}

func buildSubscriptionStatus(c *ui.Context, model SubscriptionModel, actions SubscriptionActions) {
	switch {
	case model.Err != nil && !model.HasData:
		kit.Card(c, func() { catalogErrorState(c, model.Err, actions.Retry) })
	case model.Loading && !model.HasData:
		kit.Card(c, func() { kit.LoadingState(c, "正在加载会员、余额与订阅目录…") })
	case model.Err != nil:
		kit.ToastOnChange(c, "subscription-retained-member", retainedCatalogText(model.Err), true, "", nil)
	}
	// 有数据时的刷新中状态由页头 RefreshButton 原地反馈（“刷新中…”），
	// 不再弹出提示条撑动布局。
}

// retainedCatalogText 刷新失败但保留上次数据时的提示：错误文案 + 可选技术原因。
func retainedCatalogText(err error) string {
	text := err.Error()
	if detail := ports.ErrorDetail(err); detail != "" {
		text += "（原因：" + detail + "）"
	}
	return text + "；当前显示上一次成功数据，可刷新重试。"
}

// catalogErrorState 目录级错误态：主文案（已含目录名）+ 可选技术细节（如
// HTTP 502 或解码原因，便于反馈问题时直接说明）+ 重试。方案与加油包目录各自
// 独立，一个目录失败只在本卡内显示，不影响会员区与其他目录。
func catalogErrorState(c *ui.Context, err error, retry func()) {
	t := c.Theme()
	ui.Column(c).FillWidth().Center().Gap(t.Space(3)).Padding(40, 24).Children(func() {
		ui.Icon(c, kit.TriangleAlert).FontSize(28).TextColor(t.Danger)
		ui.Text(c, err.Error()).FontSize(13).TextColor(t.TextMuted)
		if detail := ports.ErrorDetail(err); detail != "" {
			ui.Text(c, "原因："+detail).FontSize(12).TextColor(t.TextMuted)
		}
		if retry != nil {
			ui.Button(c, "重试").OnClick(retry)
		}
	})
}

func buildMembership(c *ui.Context, model SubscriptionModel, content SubscriptionContent) {
	t := c.Theme()
	kit.Card(c, func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(16).Children(func() {
			ui.Icon(c, kit.Crown).FontSize(26).TextColor(t.Accent)
			ui.Column(c).Grow(1).MinWidth(0).Gap(4).Children(func() {
				ui.Text(c, content.MemberName).FontSize(18).Bold()
				ui.Text(c, content.MemberDetail).FontSize(12).TextColor(t.TextMuted)
			})
			if content.ExpiryLabel != "" {
				kit.Badge(c, content.ExpiryLabel, content.Tone)
			}
		})
	})
	ui.Row(c).FillWidth().Wrap().Gap(12).Children(func() {
		kit.StatCard(c, "可用积分余额", creditText(model.Balance.Balance), "来自余额接口的当前可用值", kit.ToneInfo).Grow(1).MinWidth(0)
		kit.StatCard(c, "本周期已用 / 总量", creditText(model.Credits.UsedCredits)+" / "+creditText(model.Credits.TotalCredits), "仅统计当前订阅周期", kit.ToneSuccess).Grow(1).MinWidth(0)
	})
	used, total := creditNumber(model.Credits.UsedCredits), creditNumber(model.Credits.TotalCredits)
	percent := 0.0
	if total > 0 {
		percent = used / total * 100
	}
	kit.Card(c, func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(16).Children(func() {
			ui.Column(c).Grow(1).Gap(3).Children(func() {
				kit.SectionTitle(c, "当前订阅周期额度")
				ui.Text(c, "已用 "+creditText(model.Credits.UsedCredits)+" / 总额度 "+creditText(model.Credits.TotalCredits)+" 积分").FontSize(12).TextColor(t.TextMuted)
			})
			ui.Text(c, fmt.Sprintf("%.0f%%", percent)).FontSize(18).Bold()
		})
		kit.Progress(c, percent)
	})
}

// buildPaymentPanel 支付面板：商品/金额/状态与收银台操作。二维码经 netimage
// 远程加载（占位 → 淡入），收银台倒计时按秒重绘（c.After）；状态文案由
// app 按 PaymentTerminal 投影，终态优先于过期。倒计时用服务器校时
// （now+ClockOffset）：过期时刻是网关服务器时钟口径，本机偏差不影响。
// 渠道文案固定为支付宝：网关收银台（简付）不回传渠道类型，客户端按产品
// 口径明示支付方式，避免用户面对二维码不知该用哪个 App 扫。
func buildPaymentPanel(c *ui.Context, payment *PaymentModel, actions SubscriptionActions, now time.Time) {
	t := c.Theme()
	serverNow := now.Add(payment.ClockOffset)
	kit.Card(c, func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
			kit.SectionTitle(c, "支付宝支付").Grow(1)
			if payment.Polling {
				kit.Badge(c, "等待支付", kit.ToneInfo)
			}
		})
		if payment.Pending {
			ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Spinner(c)
				ui.Text(c, "正在创建订单并获取支付宝支付二维码…").FontSize(12).TextColor(t.TextMuted)
			})
			return
		}
		ui.Column(c).Gap(6).Children(func() {
			ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
				ui.Text(c, payment.TargetName).FontSize(15).Bold().Grow(1).MinWidth(0)
				ui.Text(c, "¥ "+formatCents(payment.AmountCents)).FontSize(18).Bold()
			})
			if payment.OrderID != "" {
				ui.Text(c, "订单号 "+payment.OrderID).FontSize(12).TextColor(t.TextMuted)
			}
			statusLine := payment.Status
			if payment.Err != "" && payment.Polling {
				statusLine += " · 查询重试中：" + payment.Err
			}
			ui.Text(c, statusLine).FontSize(12).TextColor(t.TextMuted)
			if payment.Status == "等待支付" && !payment.PayExpireAt.IsZero() {
				left := payment.PayExpireAt.Sub(serverNow)
				if left > 0 {
					ui.Text(c, fmt.Sprintf("收银台剩余 %ds，请在过期前完成支付", int(math.Ceil(left.Seconds())))).FontSize(12).TextColor(t.Warning)
					c.After(timeUntilNextSecond(left))
				}
			}
		})
		if payment.QrcodeURL != "" && payment.Status == "等待支付" {
			ui.Column(c).Gap(4).Children(func() {
				netimage.Image(c, payment.QrcodeURL, netimage.Options{Fit: ui.Contain}).Size(160, 160).Radius(8)
				ui.Text(c, "打开支付宝扫一扫，或在浏览器中打开收银台完成支付").FontSize(12).TextColor(t.TextMuted)
			})
		}
		if payment.PayURL != "" {
			ui.Text(c, payment.PayURL).FontSize(11).TextColor(t.TextMuted).Selectable()
		}
		ui.Row(c).FillWidth().Gap(8).Children(func() {
			copyBtn := ui.Button(c, "复制链接")
			if payment.PayURL == "" {
				copyBtn.Disabled(true)
			} else {
				copyBtn.OnClick(actions.CopyPayURL)
			}
			openBtn := ui.Button(c, "在浏览器打开")
			if payment.PayURL == "" {
				openBtn.Disabled(true)
			} else {
				openBtn.OnClick(actions.OpenPayURL)
			}
			ui.Row(c).Grow(1)
			ui.Button(c, "关闭").OnClick(actions.ClosePayment)
		})
	})
}

func buildPlanCatalog(c *ui.Context, content SubscriptionContent, model SubscriptionModel, actions SubscriptionActions) {
	ui.Column(c).FillWidth().Gap(10).Children(func() {
		kit.SectionTitle(c, "订阅方案")
		ui.Text(c, "Lite / Standard / Pro / Max 为付费方案；free 仅表示试用档。当前档与低档不可付款。").FontSize(12).TextColor(c.Theme().TextMuted)
	})
	// 方案目录独立于其他目录：失败只在本卡重试；刷新失败但仍有上次数据时
	// 保留数据并提示。加载中显示占位。
	switch {
	case model.PlansReady:
		if model.PlansErr != nil {
			kit.ToastOnChange(c, "subscription-retained-plans", retainedCatalogText(model.PlansErr), true, "", nil)
		}
	case model.PlansErr != nil:
		kit.Card(c, func() { catalogErrorState(c, model.PlansErr, actions.Retry) })
		return
	case model.Loading:
		kit.Card(c, func() { kit.LoadingState(c, "正在加载方案目录…") })
		return
	default:
		kit.Card(c, func() {
			kit.EmptyState(c, "暂无可订阅方案", "目录为空，具体方案与价格以网关下发的目录为准")
		})
		return
	}
	if len(content.Plans) == 0 {
		kit.Card(c, func() {
			kit.EmptyState(c, "暂无可订阅方案", "目录为空，具体方案与价格以网关下发的目录为准")
		})
		return
	}
	for i := 0; i < len(content.Plans); i += 2 {
		end := min(i+2, len(content.Plans))
		ui.Row(c).FillWidth().AlignItems(ui.Stretch).Gap(12).Children(func() {
			for _, plan := range content.Plans[i:end] {
				buildPlanCard(c, plan, content, model, actions).Grow(1).MinWidth(0)
			}
			if end-i == 1 {
				ui.Row(c).Grow(1).MinWidth(0)
			}
		})
	}
}

func buildPlanCard(c *ui.Context, plan billing.SubscriptionPlan, content SubscriptionContent, model SubscriptionModel, actions SubscriptionActions) ui.Element {
	t := c.Theme()
	return kit.Card(c, func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
			ui.Text(c, plan.Name).FontSize(16).Bold().Grow(1)
			if plan.State == billing.PlanStateCurrent {
				kit.Badge(c, "当前方案", kit.ToneSuccess)
			} else if plan.Recommended {
				kit.Badge(c, "推荐", kit.ToneInfo)
			}
		})
		ui.Text(c, fmt.Sprintf("¥ %.2f", plan.Price)).FontSize(24).Bold()
		ui.Text(c, "每月 · 每周期到账 "+billing.FormatCredits(plan.Credits)+" 积分").FontSize(12).TextColor(t.TextMuted)
		description := strings.TrimSpace(plan.Description)
		if description == "" {
			description = "暂无方案说明"
		}
		ui.Text(c, description).FontSize(12).TextColor(t.TextMuted)
		ui.Column(c).Gap(5).Children(func() {
			for _, feature := range plan.Features {
				ui.Row(c).FillWidth().Gap(6).Children(func() {
					ui.Icon(c, kit.Check).FontSize(14).TextColor(t.Success)
					ui.Text(c, feature).Grow(1).MinWidth(0).FontSize(12)
				})
			}
		})
		button := ui.Button(c, plan.CtaLabel).FillWidth()
		if target, ok := billing.ResolvePlanPaymentTarget(plan, model.Plans, content.HasSubscription); ok && model.Payment == nil {
			button.OnClick(func() { actions.Pay(target) })
		} else {
			button.Disabled(true)
		}
	})
}

func buildPackCatalog(c *ui.Context, content SubscriptionContent, model SubscriptionModel, state *SubscriptionState, actions SubscriptionActions) {
	// 加油包与余额充值共用一个目录叶：失败只在本卡重试；刷新失败但仍有上次
	// 数据时保留并提示。加载中显示占位。
	switch {
	case model.PacksReady:
		if model.PacksErr != nil {
			kit.ToastOnChange(c, "subscription-retained-packs", retainedCatalogText(model.PacksErr), true, "", nil)
		}
	case model.PacksErr != nil:
		kit.SectionTitle(c, "积分加油包 / 余额充值")
		kit.Card(c, func() { catalogErrorState(c, model.PacksErr, actions.Retry) })
		return
	case model.Loading:
		kit.SectionTitle(c, "积分加油包 / 余额充值")
		kit.Card(c, func() { kit.LoadingState(c, "正在加载加油包与余额充值目录…") })
		return
	}
	packs, recharges := splitPacks(content.Packs)
	if len(packs) > 0 {
		ui.Column(c).FillWidth().Gap(10).Children(func() {
			kit.SectionTitle(c, "积分加油包")
			ui.Text(c, packPermissionText(content)).FontSize(12).TextColor(c.Theme().TextMuted)
		})
		ui.Row(c).FillWidth().AlignItems(ui.Stretch).Gap(12).Children(func() {
			for _, pack := range packs {
				buildPackCard(c, pack, model, actions).Grow(1).MinWidth(0)
			}
		})
	}
	if len(recharges) > 0 {
		ui.Column(c).FillWidth().Gap(10).Children(func() {
			kit.SectionTitle(c, "余额充值")
			ui.Text(c, "任何登录用户都可以充值余额，积分实时到账；不受加油包增购权益限制。").FontSize(12).TextColor(c.Theme().TextMuted)
		})
		ui.Row(c).FillWidth().AlignItems(ui.Stretch).Gap(12).Children(func() {
			for _, pack := range recharges {
				buildPackCard(c, pack, model, actions).Grow(1).MinWidth(0)
			}
			buildCustomRechargeCard(c, model, state, actions).Grow(1).MinWidth(0)
		})
	}
	if len(packs) == 0 && len(recharges) == 0 {
		kit.Card(c, func() {
			kit.EmptyState(c, "暂无可增购加油包", "目录为空，不会以本地价格冒充可购买项目")
		})
	}
}

// buildCustomRechargeCard 自定义金额充值卡：金额输入（整数元）、按最低价
// 在售充值条目费率的实时积分预览、解析失败的行内校验文案与提交按钮。
// 说明文案由费率目录派生（¥1 = X 积分，无在售费率条目时只显示最低金额）；
// 支付面板打开期间按钮禁用（与其他支付 CTA 同一并发口径）。
func buildCustomRechargeCard(c *ui.Context, model SubscriptionModel, state *SubscriptionState, actions SubscriptionActions) ui.Element {
	t := c.Theme()
	return kit.Card(c.Key("custom-recharge-card"), func() {
		ui.Text(c, "自定义金额").FontSize(14).Bold()
		ui.Text(c, rechargeRateCaption(model.Packs)).FontSize(12).TextColor(t.TextMuted)
		ui.TextInput(c, &state.RechargeAmount).Placeholder("输入整数金额（元），最低 10").FillWidth()
		if preview := rechargeCreditsPreview(model.Packs, state.RechargeAmount); preview != "" {
			ui.Text(c, "预计到账 "+preview+" 积分").FontSize(12).TextColor(t.Success)
		}
		if state.RechargeAmountError != "" {
			ui.Text(c, state.RechargeAmountError).FontSize(12).TextColor(t.Danger)
		}
		button := ui.Button(c, "立即充值").FillWidth()
		if actions.SubmitRecharge == nil || model.Payment != nil {
			button.Disabled(true)
		} else {
			button.OnClick(actions.SubmitRecharge)
		}
	})
}

// rechargeCreditsPreview 草稿的实时积分预览：解析合法金额后按目录中最低价
// 在售充值条目的费率换算；金额非法/无费率条目时不显示预览（返回空串）。
func rechargeCreditsPreview(packs []billing.Pack, draft string) string {
	rate, ok := billing.CheapestRechargePack(packs)
	if !ok {
		return ""
	}
	cents, err := billing.ParseRechargeAmountYuan(draft)
	if err != nil {
		return ""
	}
	return billing.RechargeCreditsPreview(rate.PriceCents, rate.Credits, cents)
}

// rechargeRateCaption 自定义金额卡的费率说明文案：有在售充值条目时按最低价
// 条目派生「¥1 = X 积分 · 最低 10 元」（X 最多两位小数）；费率缺失或非法
// 时只显示「最低 10 元」，不以本地固定数字冒充费率。
func rechargeRateCaption(packs []billing.Pack) string {
	rate, ok := billing.CheapestRechargePack(packs)
	if !ok {
		return "最低 10 元"
	}
	perYuan := billing.RechargeCreditsPreview(rate.PriceCents, rate.Credits, 100)
	if perYuan == "" {
		return "最低 10 元"
	}
	return "¥1 = " + perYuan + " 积分 · 最低 10 元"
}

func splitPacks(packs []billing.SubscriptionPack) (regular, recharges []billing.SubscriptionPack) {
	for _, pack := range packs {
		if pack.Kind == billing.PackKindRecharge {
			recharges = append(recharges, pack)
		} else {
			regular = append(regular, pack)
		}
	}
	return regular, recharges
}

func buildPackCard(c *ui.Context, pack billing.SubscriptionPack, model SubscriptionModel, actions SubscriptionActions) ui.Element {
	t := c.Theme()
	return kit.Card(c, func() {
		ui.Text(c, pack.Name).FontSize(14).Bold()
		ui.Text(c, billing.FormatCredits(pack.Credits)+" 积分").FontSize(20).Bold().TextColor(t.Accent)
		ui.Text(c, fmt.Sprintf("¥ %.2f", pack.Price)).FontSize(12).TextColor(t.TextMuted)
		button := ui.Button(c, pack.CtaLabel).FillWidth()
		if target, ok := billing.ResolvePackPaymentTarget(pack, model.Packs); ok && model.Payment == nil {
			button.OnClick(func() { actions.Pay(target) })
		} else {
			button.Disabled(true)
		}
	})
}

func packPermissionText(content SubscriptionContent) string {
	if member.CanFeature(content.Input, member.FeaturePackPurchase) {
		return "当前档位权益允许增购加油包，支付后积分实时到账。"
	}
	if content.Trial == member.TrialActive || content.Trial == member.TrialExpired {
		return "体验档不包含加油包增购权益，需先订阅付费方案。"
	}
	return "当前权益未开放加油包增购；余额多少不会改变权限。"
}

// formatCents 分转元的两位小数展示（¥ 前缀由调用方拼接）。
func formatCents(cents int64) string {
	return strconv.FormatFloat(float64(cents)/100, 'f', 2, 64)
}

// timeUntilNextSecond 距离下个整秒的时长（倒计时文案按秒跳动）。
func timeUntilNextSecond(left time.Duration) time.Duration {
	return left - time.Duration((left-1)/time.Second)*time.Second
}

func creditText(raw string) string {
	if strings.TrimSpace(raw) == "" {
		return "--"
	}
	return raw
}

func creditNumber(raw string) float64 {
	value, err := strconv.ParseFloat(strings.TrimSpace(raw), 64)
	if err != nil || math.IsNaN(value) || math.IsInf(value, 0) {
		return 0
	}
	return value
}
