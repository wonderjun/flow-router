package fake

import (
	"fmt"
	"time"

	"flow-router/internal/domain/billing"
)

// rngSource 抽象随机源（*rand.Rand 即满足），便于测试注入。
type rngSource interface {
	IntN(n int) int
	Float64() float64
}

// 用量种子：按天生成，服务类型与来源按固定分布随机（math/rand/v2 固定种子）。
// billed 为十进制字符串；失败记录 billed=0 / settlement=no_usage；
// 少量 success 记录 settlement=deduct_failed（账本未实扣，billed=0）。
func seedUsage(rng rngSource, nextID func() string, acc *account, now time.Time, days, basePerDay int) []billing.UsageRecord {
	type svcSpec struct {
		key, name, id, label string
	}
	svcs := []svcSpec{
		{"flow-gpt-4o", "GPT-4o", "flow-gpt-4o", billing.ServiceTypeLLM},
		{"flow-claude-sonnet", "Claude Sonnet", "flow-claude-sonnet", billing.ServiceTypeLLM},
		{"web-search-pro", "网页搜索", "svc-web-search", billing.ServiceTypeWebSearch},
		{"web-fetcher", "网页获取", "svc-web-fetch", billing.ServiceTypeWebFetch},
		{"img-flow-vision", "Flow 生图", "img-flow-vision", billing.ServiceTypeImageGen},
	}
	keyIDs := []string{acc.userName + "-key-1", acc.userName + "-key-2"}
	groupIDs := []string{groupA, groupB, groupC}

	records := make([]billing.UsageRecord, 0, days*basePerDay+4)
	for d := days; d >= 1; d-- {
		// 第 d 天的记录落在 [now-d 天, now-d+1 天) 内，保证整批数据都在
		// [now-days, now) 的演示窗口里。
		dayBase := now.AddDate(0, 0, -d)
		count := basePerDay + rng.IntN(4)
		for i := 0; i < count; i++ {
			at := dayBase.Add(time.Duration(rng.IntN(24*3600)) * time.Second)
			if !at.Before(now) {
				at = now.Add(-time.Duration(1+rng.IntN(3600)) * time.Second)
			}
			svc := svcs[svcRoll(rng)]
			failed := rng.IntN(100) < 8
			deductFailed := !failed && rng.IntN(100) < 4
			settlement := billing.SettlementSettled
			switch {
			case failed:
				settlement = billing.SettlementNoUsage
			case deductFailed:
				settlement = billing.SettlementDeductFailed
			}
			billed := "0"
			if settlement == billing.SettlementSettled {
				billed = fmt.Sprintf("%.4f", 0.01+rng.Float64()*0.4)
			}
			latency := int64(350 + rng.IntN(12000))
			if failed {
				latency = int64(80 + rng.IntN(900))
			}
			source := billing.SourceFlowClient
			keyID := ""
			if rng.IntN(100) < 30 {
				source = billing.SourceAPIKey
				keyID = keyIDs[rng.IntN(len(keyIDs))]
			}
			groupID := groupIDs[rng.IntN(len(groupIDs))]

			records = append(records, billing.UsageRecord{
				RequestID:         nextID(),
				ModelID:           svc.id,
				ModelName:         svc.name,
				ModelKey:          svc.key,
				RequestAt:         at,
				LatencyMs:         latency,
				Status:            statusOf(failed),
				Stream:            svc.label == billing.ServiceTypeLLM && rng.IntN(100) < 70,
				InputTokens:       int64(200 + rng.IntN(4000)),
				OutputTokens:      int64(50 + rng.IntN(1200)),
				CacheReadTokens:   int64(rng.IntN(800)),
				CacheWriteTokens:  int64(rng.IntN(400)),
				CreditsTotal:      billed,
				BilledCredits:     billed,
				PlatformGroupID:   groupID,
				PlatformGroupName: groupNames[groupID],
				Source:            source,
				ApiKeyID:          keyID,
				ServiceType:       svc.label,
				ServiceTypeLabel:  svcLabel(svc.label),
				UpstreamCredits:   upstreamOf(svc.label),
				SettlementStatus:  settlement,
			})
		}
	}
	return records
}

// svcRoll 服务类型分布：llm 68% / web_search 12% / web_fetch 12% / image_gen 8%。
func svcRoll(rng rngSource) int {
	r := rng.IntN(100)
	switch {
	case r < 68:
		return rng.IntN(2)
	case r < 80:
		return 2
	case r < 92:
		return 3
	default:
		return 4
	}
}

func statusOf(failed bool) string {
	if failed {
		return billing.UsageStatusFailed
	}
	return billing.UsageStatusSuccess
}

// svcLabel 服务类型中文标签（与 billing.ServiceTypeLabel 口径一致，种子直填）。
func svcLabel(serviceType string) string {
	switch serviceType {
	case billing.ServiceTypeLLM:
		return "LLM"
	case billing.ServiceTypeWebSearch:
		return "搜索"
	case billing.ServiceTypeWebFetch:
		return "网页"
	case billing.ServiceTypeImageGen:
		return "图片生成"
	}
	return serviceType
}

// upstreamOf 上游 credits 消耗（web_search 计上游 credits，其余为 0）。
func upstreamOf(serviceType string) int64 {
	if serviceType == billing.ServiceTypeWebSearch {
		return 1
	}
	return 0
}
