package agentcfg

import (
	"slices"

	"flow-router/internal/domain/catalog"
)

// reasoningEfforts 按网关 reasoningConfig.levels 的顺序输出档位；allowed 非空时只保留其中的值，
// 无声明回退 low/high/max。
func reasoningEfforts(model catalog.Model, allowed []string) []string {
	efforts := make([]string, 0)
	if levels, ok := model.ReasoningConfig["levels"].([]any); ok {
		for _, raw := range levels {
			level, ok := raw.(map[string]any)
			if !ok {
				continue
			}
			key, _ := level["key"].(string)
			if key == "" || (allowed != nil && !slices.Contains(allowed, key)) || slices.Contains(efforts, key) {
				continue
			}
			efforts = append(efforts, key)
		}
	}
	if len(efforts) == 0 {
		return []string{"low", "high", "max"}
	}
	return efforts
}

func stringSlice(values []string) []any {
	out := make([]any, 0, len(values))
	for _, v := range values {
		out = append(out, v)
	}
	return out
}
