package settings

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"flow-router/internal/domain/billing"
	"flow-router/internal/domain/member"
	"flow-router/internal/views/kit"
)

// BuildSubscription 构建订阅管理页。页面自身滚动，方案/加油包 CTA 只触发本地
// 提示；权限来自 entitlement，既不由余额推导，也不伪造已订阅状态。
func BuildSubscription(c *ui.Context, model SubscriptionModel, state *SubscriptionState, actions SubscriptionActions, now time.Time) {
	ui.Scroll(c.Key("subscription-scroll")).Fill().MinWidth(0).TrackScroll(&state.Scroll).Children(func() {
		ui.Column(c).FillWidth().MinWidth(0).Gap(16).Children(func() {
			kit.PageHeader(c, "订阅管理", "", func() {
				kit.RefreshButton(c, "刷新", model.Loading, actions.Refresh)
			})
			if state.Notice != "" {
				kit.Alert(c, kit.ToneInfo, state.Notice, nil)
			}
			buildSubscriptionStatus(c, model, actions)
			if model.HasData {
				content := ProjectSubscription(model, now)
				buildMembership(c, model, content)
				buildPlanCatalog(c, content, actions)
				buildPackCatalog(c, content, actions)
				ui.Text(c, "本页仅展示方案与权益，支付即将开放；不会创建订单、外跳或改变当前订阅。").FontSize(12).TextColor(c.Theme().TextMuted)
			}
		})
	})
}

func buildSubscriptionStatus(c *ui.Context, model SubscriptionModel, actions SubscriptionActions) {
	switch {
	case model.Err != nil && !model.HasData:
		kit.Card(c, func() { kit.ErrorState(c, model.Err.Error(), actions.Retry) })
	case model.Loading && !model.HasData:
		kit.Card(c, func() { kit.LoadingState(c, "正在加载会员、余额与订阅目录…") })
	case model.Err != nil:
		kit.Alert(c, kit.ToneWarning, model.Err.Error()+"；当前保留上一次成功数据，可刷新重试。", nil)
	}
	// 有数据时的刷新中状态由页头 RefreshButton 原地反馈（“刷新中…”），
	// 不再弹出提示条撑动布局。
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

func buildPlanCatalog(c *ui.Context, content SubscriptionContent, actions SubscriptionActions) {
	ui.Column(c).FillWidth().Gap(10).Children(func() {
		kit.SectionTitle(c, "订阅方案")
		ui.Text(c, "Lite / Standard / Pro / Max 为付费方案；free 仅表示试用档。当前档与低档不可付款。").FontSize(12).TextColor(c.Theme().TextMuted)
	})
	if len(content.Plans) == 0 {
		kit.Card(c, func() {
			kit.EmptyState(c, "暂无可订阅方案", "目录为空，具体方案与价格以支付开放后的页面为准")
		})
		return
	}
	for i := 0; i < len(content.Plans); i += 2 {
		end := min(i+2, len(content.Plans))
		ui.Row(c).FillWidth().AlignItems(ui.Stretch).Gap(12).Children(func() {
			for _, plan := range content.Plans[i:end] {
				buildPlanCard(c, plan, actions).Grow(1).MinWidth(0)
			}
			if end-i == 1 {
				ui.Row(c).Grow(1).MinWidth(0)
			}
		})
	}
}

func buildPlanCard(c *ui.Context, plan billing.SubscriptionPlan, actions SubscriptionActions) ui.Element {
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
		// 支付不可用原因与 CTA 同卡相邻：用户看到按钮时就知道为什么不能付，
		// 不必滚到页脚找解释。
		button := ui.Button(c, plan.CtaLabel).FillWidth()
		if plan.Payable {
			button.OnClick(actions.Pay)
			kit.Note(c, "支付尚未开放，不会创建订单或改变订阅。")
		} else {
			button.Disabled(true)
			if plan.State != billing.PlanStateCurrent {
				kit.Note(c, "支付尚未开放；当前档与低档不可付款，不会创建订单或改变订阅。")
			}
		}
	})
}

func buildPackCatalog(c *ui.Context, content SubscriptionContent, actions SubscriptionActions) {
	ui.Column(c).FillWidth().Gap(10).Children(func() {
		kit.SectionTitle(c, "积分加油包")
		ui.Text(c, packPermissionText(content)).FontSize(12).TextColor(c.Theme().TextMuted)
	})
	if len(content.Packs) == 0 {
		kit.Card(c, func() {
			kit.EmptyState(c, "暂无可增购加油包", "目录为空，不会以本地价格冒充可购买项目")
		})
		return
	}
	ui.Row(c).FillWidth().AlignItems(ui.Stretch).Gap(12).Children(func() {
		for _, pack := range content.Packs {
			buildPackCard(c, pack, actions).Grow(1).MinWidth(0)
		}
	})
}

func buildPackCard(c *ui.Context, pack billing.SubscriptionPack, actions SubscriptionActions) ui.Element {
	t := c.Theme()
	return kit.Card(c, func() {
		ui.Text(c, pack.Name).FontSize(14).Bold()
		ui.Text(c, billing.FormatCredits(pack.Credits)+" 积分").FontSize(20).Bold().TextColor(t.Accent)
		ui.Text(c, fmt.Sprintf("¥ %.2f", pack.Price)).FontSize(12).TextColor(t.TextMuted)
		button := ui.Button(c, pack.CtaLabel).FillWidth()
		if pack.Purchasable {
			button.OnClick(actions.Pay)
		} else {
			button.Disabled(true)
		}
		kit.Note(c, "支付尚未开放，不会创建订单或改变订阅。")
	})
}

func packPermissionText(content SubscriptionContent) string {
	if member.CanFeature(content.Input, member.FeaturePackPurchase) {
		return "当前档位权益允许增购加油包；支付尚未开放。"
	}
	if content.Trial == member.TrialActive || content.Trial == member.TrialExpired {
		return "体验档不包含加油包增购权益，需先订阅付费方案。"
	}
	return "当前权益未开放加油包增购；余额多少不会改变权限。"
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
