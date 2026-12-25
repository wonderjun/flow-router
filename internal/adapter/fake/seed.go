package fake

import (
	"fmt"
	"time"

	"flow-router/internal/domain/apikey"
	"flow-router/internal/domain/billing"
	"flow-router/internal/domain/member"
)

// 演示账号契约：身份固定与时钟无关，数据相对 now 生成。
// 与 adaptertest 的种子账号常量保持一致（fake_test 每批跑契约防漂移）。
const (
	demoUserName  = "demo"
	demoPassword  = "demo123"
	demoEmail     = "demo@flow.dev"
	trialUserName = "trial"
	trialPassword = "trial123"
	trialEmail    = "trial@flow.dev"
)

// 平台分组 ID（模型目录与 Key 授权共用）。
const (
	groupA = "grp-pool-a"
	groupB = "grp-pool-b"
	groupC = "grp-pool-c"
)

// seed 注入全部演示数据（须持锁或在构造期调用）。
func (g *Gateway) seed(now time.Time) {
	g.plans = seedPlans()
	g.packs = seedPacks()
	g.models = seedModels()
	g.accounts[demoUserName] = g.seedDemoAccount(now)
	g.accounts[trialUserName] = g.seedTrialAccount(now)
}

// seedDemoAccount 付费 pro 账号：订阅中、余额充足、30 天用量、6 把密钥。
func (g *Gateway) seedDemoAccount(now time.Time) *account {
	startAt := now.AddDate(0, 0, -20).Truncate(time.Second)
	expireAt := now.AddDate(0, 0, 10).Truncate(time.Second)
	acc := &account{
		userID:       "usr-demo-0001",
		userName:     demoUserName,
		email:        demoEmail,
		password:     demoPassword,
		registerTime: startAt.AddDate(0, -2, -10),
		subscription: &subRow{
			subID:    "sub-demo-0001",
			planID:   "plan-pro",
			planCode: member.PlanCodePro,
			planName: "Pro",
			startAt:  startAt,
			expireAt: expireAt,
		},
		// 上一周期已耗尽 1000（两次周期发放），本周期 500 用剩 327.5。
		lifetimeGranted: 1500,
	}
	acc.cycleCredits = 500
	acc.grants = []billing.Grant{{
		GrantID:          "grant-demo-cycle3",
		SourceType:       "subscription_cycle",
		CreditsGranted:   "500",
		CreditsRemaining: "327.5",
		GrantedAt:        startAt,
		ExpireAt:         &expireAt,
	}}
	acc.keys = g.seedKeys(acc, now)
	acc.usage = seedUsage(g.rng, func() string { return g.nextID("req") }, acc, now, 30, 3)
	return acc
}

// seedTrialAccount 免费体验账号：注册 25 天，订阅 30 天剩 5 天（触发
// ≤7 天临期提醒），注册赠 5 积分未动。
func (g *Gateway) seedTrialAccount(now time.Time) *account {
	startAt := now.AddDate(0, 0, -25).Truncate(time.Second)
	expireAt := startAt.AddDate(0, 0, 30).Truncate(time.Second)
	acc := &account{
		userID:       "usr-trial-0001",
		userName:     trialUserName,
		email:        trialEmail,
		password:     trialPassword,
		registerTime: startAt,
		subscription: &subRow{
			subID:    "sub-trial-0001",
			planID:   "plan-free",
			planCode: member.PlanCodeFree,
			planName: "Free",
			startAt:  startAt,
			expireAt: expireAt,
		},
		cycleCredits:    5,
		lifetimeGranted: 5,
	}
	acc.grants = []billing.Grant{{
		GrantID:          "grant-trial-register",
		SourceType:       "register",
		CreditsGranted:   "5",
		CreditsRemaining: "5",
		GrantedAt:        startAt,
		ExpireAt:         &expireAt,
	}}
	acc.keys = g.seedKeys(acc, now)
	acc.usage = seedUsage(g.rng, func() string { return g.nextID("req") }, acc, now, 20, 1)
	return acc
}

// seedKeys 生成 6 把状态/限额/有效期/授权各异的密钥（明文从不存储）。
func (g *Gateway) seedKeys(acc *account, now time.Time) []apikey.Key {
	longExpire := now.AddDate(0, 6, 0)
	midExpire := now.AddDate(0, 1, 0)
	soonExpire := now.AddDate(0, 0, 1)
	expiredAt := now.AddDate(0, 0, -2)
	farExpire := time.Date(2099, 12, 1, 0, 0, 0, 0, time.UTC)
	lastUsed := now.Add(-2 * time.Hour)
	lastUsed2 := now.AddDate(0, 0, -3)

	specs := []struct {
		name     string
		desc     string
		status   string
		limit    *string
		used     string
		expire   time.Time
		groups   []string
		lastUsed *time.Time
	}{
		{"生产环境", "主服务调用", apikey.StatusActive, strPtr("200"), "87.5", longExpire, []string{groupA, groupB}, &lastUsed},
		{"CI 自动化", "流水线冒烟", apikey.StatusActive, nil, "12", farExpire, []string{groupA, groupB, groupC}, &lastUsed2},
		{"已吊销旧钥", "泄漏后轮换", apikey.StatusRevoked, strPtr("100"), "100", midExpire, []string{groupA}, nil},
		{"过期调试钥", "临时排查用", apikey.StatusActive, strPtr("50"), "50", expiredAt, []string{groupB}, nil},
		{"临时体验", "小额限额", apikey.StatusActive, strPtr("5"), "4.8", soonExpire, []string{groupC}, nil},
		{"备用全组钥", "灾难恢复", apikey.StatusActive, nil, "0", midExpire, []string{groupA}, nil},
	}
	keys := make([]apikey.Key, 0, len(specs))
	for i, s := range specs {
		keys = append(keys, apikey.Key{
			KeyID:            acc.userName + "-key-" + strconvSeq(i+1),
			Name:             s.name,
			Description:      s.desc,
			KeyPrefix:        "fk-" + []string{"d3", "9a", "1f", "c7", "5b", "e0"}[i] + "****",
			CreditLimit:      s.limit,
			CreditUsed:       s.used,
			ExpireAt:         s.expire,
			Status:           s.status,
			LastUsedAt:       s.lastUsed,
			CreatedAt:        acc.registerTime.AddDate(0, 0, i),
			PlatformGroupIDs: append([]string(nil), s.groups...),
		})
	}
	acc.seqKey = len(specs)
	return keys
}

// seedPlans 四个付费档位（free 不下发），种子值与网关 bootstrap.go 对齐。
func seedPlans() []billing.Plan {
	paid := []struct {
		code, name string
		cents      int64
		credits    int64
		sort       int
		desc       string
		display    []string
		rec        bool
	}{
		{member.PlanCodeLite, "Lite", 3990, 210, 1, "适合体验 FlowCloud 与轻度日常对话",
			[]string{"全部功能免费开放", "每周期到账 210 积分", "AI 生图能力", "可购积分加油包"}, false},
		{member.PlanCodeStandard, "Standard", 5990, 320, 2, "适合日常对话、开发辅助与偶尔的 Agent 任务",
			[]string{"全部功能免费开放", "每周期到账 320 积分", "AI 生图能力", "可购积分加油包"}, false},
		{member.PlanCodePro, "Pro", 11990, 650, 3, "适合高频开发工作流与密集 Agent 任务",
			[]string{"全部功能免费开放", "每周期到账 650 积分", "AI 生图能力", "可购积分加油包"}, true},
		{member.PlanCodeMax, "Max", 19990, 1200, 4, "适合重度使用与更高额度的长期工作流",
			[]string{"全部功能免费开放", "每周期到账 1200 积分", "AI 生图能力", "可购积分加油包"}, false},
	}
	plans := make([]billing.Plan, 0, len(paid))
	for _, s := range paid {
		plans = append(plans, billing.Plan{
			PlanID:          "plan-" + s.code,
			PlanCode:        s.code,
			PlanName:        s.name,
			PriceCents:      s.cents,
			CreditsPerCycle: fmt.Sprintf("%d", s.credits),
			Description:     s.desc,
			Features:        s.display,
			Entitlement: billing.PlanEntitlement{
				Features: map[string]bool{member.FeatureImageGen: true, member.FeaturePackPurchase: true},
				Limits:   map[string]int64{member.LimitRPM: 240},
			},
			Recommended: s.rec,
			Status:      "active",
			SortOrder:   s.sort,
		})
	}
	return plans
}

// seedPacks 三个增购积分包（与网关 defaultPacks 一致）与一个余额充值条目
// （kind=recharge，对任何登录用户开放，不受 pack_purchase 权益限制）。
func seedPacks() []billing.Pack {
	return []billing.Pack{
		{PackID: "pack-100", PackName: "加油包 100", Credits: "100", PriceCents: 1950, Kind: billing.PackKindPack, Status: "active", SortOrder: 1},
		{PackID: "pack-300", PackName: "加油包 300", Credits: "300", PriceCents: 5800, Kind: billing.PackKindPack, Status: "active", SortOrder: 2},
		{PackID: "pack-1000", PackName: "加油包 1000", Credits: "1000", PriceCents: 19200, Kind: billing.PackKindPack, Status: "active", SortOrder: 3},
		{PackID: "recharge-30", PackName: "余额充值 ¥30", Credits: "150", PriceCents: 3000, Kind: billing.PackKindRecharge, Status: "active", SortOrder: 4},
	}
}

func strPtr(s string) *string { return &s }
