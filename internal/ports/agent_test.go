package ports

import (
	"slices"
	"testing"
)

// TestAgentOrderCoversAllKinds 锁定 Agent 同步的目标顺序：界面复选框与 Apply 顺序都取自
// AgentOrder，任何新增 AgentKind 都必须登记在这里，否则在界面上不可达。
func TestAgentOrderCoversAllKinds(t *testing.T) {
	want := []AgentKind{AgentJushu, AgentWorkbuddy, AgentCodex, AgentKimiCode, AgentOpenCode, AgentMinimaxCode, AgentQoder, AgentZCode}
	if !slices.Equal(AgentOrder, want) {
		t.Fatalf("AgentOrder = %v, want %v", AgentOrder, want)
	}
	seen := map[AgentKind]bool{}
	for _, kind := range AgentOrder {
		if kind == "" || seen[kind] {
			t.Fatalf("AgentOrder contains empty or duplicate kind: %v", AgentOrder)
		}
		seen[kind] = true
	}
}
