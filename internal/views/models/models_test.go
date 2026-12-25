package models

import (
	"testing"

	"github.com/egoist/mygo/ui"

	"flow-router/internal/domain/catalog"
)

func i64ptr(v int64) *int64 { return &v }

// testCatalog 两个模型 × 两个分组：grp-a flat 6.0、grp-b 分档首档 5.0，
// 故 grp-b 是每个模型全量目录里的最低消耗分组。
func testCatalog() []catalog.Model {
	flatA := catalog.Group{
		PlatformGroupID: "grp-a", GroupCode: "pool-a", GroupName: "优选线路",
		BillingMode: "flat", Tiers: []catalog.Tier{{
			CreditInput: "1.2", CreditOutput: "4.8", CreditCacheRead: "0.12", CreditCacheWrite: "1.2",
		}},
	}
	tieredB := catalog.Group{
		PlatformGroupID: "grp-b", GroupCode: "pool-b", GroupName: "稳定线路",
		BillingMode: "context_tier", Tiers: []catalog.Tier{
			{MaxContextTokens: i64ptr(32000), CreditInput: "1.0", CreditOutput: "4.0", CreditCacheRead: "0.1", CreditCacheWrite: "1.0"},
			{MinContextTokens: 32000, CreditInput: "2.0", CreditOutput: "8.0", CreditCacheRead: "0.2", CreditCacheWrite: "2.0"},
		},
	}
	chat := []catalog.Protocol{{ProtocolType: catalog.ProtocolOpenAI, ApiFormat: catalog.ApiFormatChatCompletions}}
	chatAnthropic := []catalog.Protocol{
		{ProtocolType: catalog.ProtocolOpenAI, ApiFormat: catalog.ApiFormatChatCompletions},
		{ProtocolType: catalog.ProtocolAnthropic, ApiFormat: catalog.ApiFormatMessages},
	}
	return []catalog.Model{
		{ModelKey: "flow-claude-sonnet", ModelName: "Claude Sonnet", SupportsReasoning: true, SupportsVision: true, SupportsToolCall: true,
			ContextWindow: 200000, MaxOutputTokens: 64000, Protocols: chatAnthropic,
			Groups: []catalog.Group{flatA, tieredB}},
		{ModelKey: "flow-deepseek-v3", ModelName: "DeepSeek V3", SupportsToolCall: true,
			ContextWindow: 128000, MaxOutputTokens: 16384, Protocols: chat,
			Groups: []catalog.Group{flatA, tieredB}},
	}
}

func render(t *testing.T, model Model, state *State, actions Actions) *ui.Tester {
	t.Helper()
	tt := ui.NewTester(func(c *ui.Context) { Build(c, model, state, actions) }, 1200, 1600)
	tt.Frame()
	return tt
}

func TestBuildRendersCardsBadgesSpecsAndRates(t *testing.T) {
	tt := render(t, Model{Models: testCatalog(), Ready: true, HasData: true}, &State{}, Actions{})
	for _, want := range []string{
		"模型", "搜索模型",
		"API Key 授权多个分组时，请求优先走最低消耗分组，失败自动切换到下一分组。",
		"Claude Sonnet", "flow-claude-sonnet", "DeepSeek V3", "flow-deepseek-v3",
		"推理 · 视觉 · 工具 · 上下文 200K · 最大输出 64K · OpenAI / Anthropic",
		"工具 · 上下文 128K · 最大输出 16.4K · OpenAI",
		"积分消耗", "积分 / 百万 Token", "输入", "输出", "缓存读", "缓存写",
		"优选线路", "稳定线路", "固定", "按上下文分档", "最低",
		"1.20", "4.80", "0.12", "≤ 32K", "> 32K", "1.00", "8.00",
	} {
		if !tt.HasText(want) {
			t.Fatalf("missing %q: %q", want, tt.Texts())
		}
	}
	// DeepSeek 没有推理/视觉能力：规格行里只有 Sonnet 带「推理 · 视觉」。
	if count := countText(tt, "推理 · 视觉 · 工具 · 上下文 200K · 最大输出 64K · OpenAI / Anthropic"); count != 1 {
		t.Fatalf("Sonnet spec line count = %d, want 1", count)
	}
	// 「最低」挂在稳定线路一行（分档首档 1.0+4.0 < flat 1.2+4.8）。
	if count := countText(tt, "最低"); count != 2 {
		t.Fatalf("最低 badge count = %d, want 2 (两张卡片各一)", count)
	}
}

func countText(tt *ui.Tester, text string) int {
	count := 0
	for _, got := range tt.Texts() {
		if got == text {
			count++
		}
	}
	return count
}

func TestBuildSearchFiltersByNameAndKey(t *testing.T) {
	state := &State{Query: "CLAUDE"}
	tt := render(t, Model{Models: testCatalog(), Ready: true, HasData: true}, state, Actions{})
	if !tt.HasText("Claude Sonnet") {
		t.Fatalf("search by name missed: %q", tt.Texts())
	}
	if tt.HasText("DeepSeek V3") {
		t.Fatalf("search leaked non-matching model: %q", tt.Texts())
	}
	state.Query = "deepseek-v3"
	tt.Frame()
	if !tt.HasText("DeepSeek V3") || tt.HasText("Claude Sonnet") {
		t.Fatalf("search by key mismatch: %q", tt.Texts())
	}
	// 无结果空态。
	state.Query = "no-such-model"
	tt.Frame()
	if !tt.HasText("没有匹配的模型") || !tt.HasText("调整搜索或分组筛选") {
		t.Fatalf("empty search state missing: %q", tt.Texts())
	}
}

func TestBuildGroupFilterScopesCardsAndRows(t *testing.T) {
	// 取消勾选稳定线路：分档行与「最低」徽标都不出现在卡片里。
	state := &State{GroupExcluded: map[string]bool{"grp-b": true}}
	tt := render(t, Model{Models: testCatalog(), Ready: true, HasData: true}, state, Actions{})
	if tt.HasText("≤ 32K") {
		t.Fatalf("excluded group rows still rendered: %q", tt.Texts())
	}
	if countText(tt, "最低") != 0 {
		t.Fatalf("lowest badge must not render on hidden group row: %q", tt.Texts())
	}
	if !tt.HasText("Claude Sonnet") || !tt.HasText("优选线路") || !tt.HasText("1.20") {
		t.Fatalf("selected group rows missing: %q", tt.Texts())
	}

	// 两个分组全部取消勾选视为全选：分档行恢复显示。
	state.GroupExcluded = map[string]bool{"grp-a": true, "grp-b": true}
	tt.Frame()
	if !tt.HasText("≤ 32K") {
		t.Fatalf("all-deselected must fall back to all-selected: %q", tt.Texts())
	}
}

func TestBuildStatesAndActionsNeverFireDuringRender(t *testing.T) {
	refreshes, retries, copies := 0, 0, 0
	actions := Actions{
		Refresh: func() { refreshes++ },
		Retry:   func() { retries++ },
		OnCopy:  func(string) { copies++ },
	}

	tt := render(t, Model{Loading: true}, &State{}, actions)
	if !tt.HasText("正在加载模型目录…") {
		t.Fatalf("loading state missing: %q", tt.Texts())
	}

	fail := render(t, Model{Err: errTest}, &State{}, actions)
	if !fail.HasText("模型目录加载失败：catalog offline") {
		t.Fatalf("error state missing: %q", fail.Texts())
	}
	_ = fail.Click("重试")
	fail.Frame()
	if retries != 1 {
		t.Fatalf("retry action count = %d, want 1", retries)
	}

	if refreshes != 0 || copies != 0 {
		t.Fatal("render triggered actions")
	}
}

type testError string

func (e testError) Error() string { return string(e) }

const errTest = testError("catalog offline")

func TestBuildCopyButtonInvokesOnCopy(t *testing.T) {
	copied := ""
	tt := render(t, Model{Models: testCatalog(), Ready: true, HasData: true}, &State{}, Actions{OnCopy: func(text string) { copied = text }})
	_ = tt.Click("复制")
	if copied != "flow-claude-sonnet" {
		t.Fatalf("copied text = %q, want first model key", copied)
	}
}

func TestVendorOfTable(t *testing.T) {
	cases := []struct {
		key, name, want string
	}{
		{"flow-gpt-4o", "GPT-4o", "OpenAI"},
		{"flow-o1-pro", "o1-pro", "OpenAI"},
		{"flow-o3-mini", "o3-mini", "OpenAI"},
		{"flow-o4-mini", "o4-mini", "OpenAI"},
		{"dall-e-3", "DALL-E 3", "OpenAI"},
		{"whisper-1", "Whisper", "OpenAI"},
		{"chatgpt-4o-latest", "ChatGPT", "OpenAI"},
		{"text-embedding-3", "Embedding v3", "OpenAI"},
		{"flow-claude-sonnet", "Claude Sonnet", "Claude"},
		{"flow-anthropic-proxy", "Anthropic Relay", "Anthropic"},
		{"flow-deepseek-r1", "DeepSeek R1", "DeepSeek"},
		{"flow-qwen-max", "Qwen Max", "Qwen"},
		{"qwq-32b", "QwQ 32B", "Qwen"},
		{"qvq-72b", "QvQ", "Qwen"},
		{"tongyi-x", "通义千问", "Qwen"},
		{"flow-gemini-flash", "Gemini Flash", "Gemini"},
		{"gemma-2-9b", "Gemma", "Gemini"},
		{"flow-kimi-k2", "Kimi K2", "Kimi"},
		{"moonshot-v1", "Moonshot", "Kimi"},
		{"glm-4.5", "GLM 4.5", "Zhipu"},
		{"chatglm-turbo", "ChatGLM", "Zhipu"},
		{"zhipu-x", "智谱清言", "Zhipu"},
		{"minimax-text-01", "MiniMax", "MiniMax"},
		{"abab6.5", "ABAB", "MiniMax"},
		{"grok-4", "Grok 4", "Grok"},
		{"xai-fast", "xAI", "Grok"},
		{"llama-3.1-70b", "Llama 3.1", "Meta"},
		{"meta-llama-4", "Meta Llama", "Meta"},
		{"mistral-large", "Mistral Large", "Mistral"},
		{"mixtral-8x7b", "Mixtral", "Mistral"},
		{"codestral-latest", "Codestral", "Mistral"},
		{"flow-unknown", "Unknown Model", ""},
	}
	for _, tc := range cases {
		t.Run(tc.key, func(t *testing.T) {
			name, icon := VendorOf(catalog.Model{ModelKey: tc.key, ModelName: tc.name})
			if name != tc.want {
				t.Fatalf("VendorOf(%q) name = %q, want %q", tc.key, name, tc.want)
			}
			if (icon != nil) != (tc.want != "") {
				t.Fatalf("VendorOf(%q) icon presence mismatch", tc.key)
			}
		})
	}
}

func TestVendorOfPriorityAndCase(t *testing.T) {
	// claude 先于 anthropic：名称同时含两者时取 Claude 系列图标。
	if name, _ := VendorOf(catalog.Model{ModelKey: "m", ModelName: "Anthropic Claude 4"}); name != "Claude" {
		t.Fatalf("claude must win over anthropic, got %q", name)
	}
	// kimi 先于 moonshot。
	if name, _ := VendorOf(catalog.Model{ModelKey: "kimi-latest", ModelName: "Moonshot Kimi"}); name != "Kimi" {
		t.Fatalf("kimi must win over moonshot, got %q", name)
	}
	// ModelKey 与 ModelName 任一命中即可，且大小写不敏感。
	if name, _ := VendorOf(catalog.Model{ModelKey: "m1", ModelName: "CLAUDE HAIKU"}); name != "Claude" {
		t.Fatalf("uppercase name match failed: %q", name)
	}
	if name, _ := VendorOf(catalog.Model{ModelKey: "flow-GLM-air", ModelName: "M"}); name != "Zhipu" {
		t.Fatalf("uppercase key match failed: %q", name)
	}
}

func TestPricingFormatting(t *testing.T) {
	cases := []struct {
		n    int64
		want string
	}{
		{0, "0"}, {999, "999"}, {1000, "1K"}, {1500, "1.5K"}, {16384, "16.4K"},
		{32000, "32K"}, {128000, "128K"}, {1000000, "1M"}, {1500000, "1.5M"},
	}
	for _, tc := range cases {
		if got := abbrevCount(tc.n); got != tc.want {
			t.Fatalf("abbrevCount(%d) = %q, want %q", tc.n, got, tc.want)
		}
	}
	// 费率统一两位小数；非零但不足 0.01 显示 <0.01。
	for raw, want := range map[string]string{"1.20": "1.20", "1.2061": "1.21", "0.1207": "0.12", "0.0049": "<0.01", "0": "0.00", "12.0604": "12.06"} {
		if got := credit(raw); got != want {
			t.Fatalf("credit(%q) = %q, want %q", raw, got, want)
		}
	}
	for _, bad := range []string{"", "  ", "abc"} {
		if got := credit(bad); got != "—" {
			t.Fatalf("credit(%q) = %q, want —", bad, got)
		}
	}
	if got := tierRangeText(catalog.Tier{MaxContextTokens: i64ptr(32000)}); got != "≤ 32K" {
		t.Fatalf("max-only range = %q", got)
	}
	if got := tierRangeText(catalog.Tier{MinContextTokens: 32000}); got != "> 32K" {
		t.Fatalf("min-only range = %q", got)
	}
	if got := tierRangeText(catalog.Tier{MinContextTokens: 32000, MaxContextTokens: i64ptr(128000)}); got != "32K–128K" {
		t.Fatalf("bounded range = %q", got)
	}
	if got := tierRangeText(catalog.Tier{}); got != "全部" {
		t.Fatalf("unbounded range = %q", got)
	}
	if billingModeLabel("flat") != "固定" || billingModeLabel("context_tier") != "按上下文分档" || billingModeLabel("x") != "x" {
		t.Fatal("billingModeLabel mismatch")
	}
}

func TestLowestGroupIndexRules(t *testing.T) {
	models := testCatalog()
	// 两个模型的分组顺序与费率一致：grp-b 首档 5.0 < grp-a flat 6.0。
	for _, m := range models {
		if got := lowestGroupIndex(m); got != 1 {
			t.Fatalf("lowestGroupIndex(%s) = %d, want 1", m.ModelKey, got)
		}
	}
	// 并列取目录顺序第一个。
	tied := catalog.Model{Groups: []catalog.Group{
		{PlatformGroupID: "g1", Tiers: []catalog.Tier{{CreditInput: "1", CreditOutput: "2"}}},
		{PlatformGroupID: "g2", Tiers: []catalog.Tier{{CreditInput: "1", CreditOutput: "2"}}},
	}}
	if got := lowestGroupIndex(tied); got != 0 {
		t.Fatalf("tie must pick catalog order first, got %d", got)
	}
	// 无 Tiers 视为无穷大，不参与竞争。
	gapless := catalog.Model{Groups: []catalog.Group{
		{PlatformGroupID: "g1"},
		{PlatformGroupID: "g2", Tiers: []catalog.Tier{{CreditInput: "9", CreditOutput: "9"}}},
	}}
	if got := lowestGroupIndex(gapless); got != 1 {
		t.Fatalf("tierless group must not win, got %d", got)
	}
	if got := lowestGroupIndex(catalog.Model{}); got != -1 {
		t.Fatalf("empty groups = %d, want -1", got)
	}
}

// TestBuildSingleTierContextTierShowsRange 单档按上下文分档的分组仍逐档显示
// 档位范围，不会被误读为固定费率。
func TestBuildSingleTierContextTierShowsRange(t *testing.T) {
	single := catalog.Model{ModelKey: "flow-x", ModelName: "Model X", Groups: []catalog.Group{
		{PlatformGroupID: "g1", GroupName: "单档分组", BillingMode: "context_tier", Tiers: []catalog.Tier{
			{MaxContextTokens: i64ptr(32000), CreditInput: "1", CreditOutput: "2", CreditCacheRead: "0.1", CreditCacheWrite: "1"},
		}},
	}}
	tt := render(t, Model{Models: []catalog.Model{single}, HasData: true}, &State{}, Actions{})
	for _, want := range []string{"≤ 32K", "1.00", "2.00", "0.10"} {
		if !tt.HasText(want) {
			t.Fatalf("single context_tier must show its tier range, missing %q: %q", want, tt.Texts())
		}
	}
}

// TestInvalidRatesRenderAsDashAndNeverWinLowest NaN/Inf/负费率显示「—」，
// 且不参与「最低」比较。
func TestInvalidRatesRenderAsDashAndNeverWinLowest(t *testing.T) {
	for _, raw := range []string{"NaN", "Inf", "+Inf", "-1", "abc", ""} {
		if got := credit(raw); got != "—" {
			t.Fatalf("credit(%q) = %q, want —", raw, got)
		}
	}
	model := catalog.Model{ModelKey: "flow-y", ModelName: "Model Y", Groups: []catalog.Group{
		{PlatformGroupID: "bad", GroupName: "坏费率", Tiers: []catalog.Tier{{CreditInput: "NaN", CreditOutput: "1"}}},
		{PlatformGroupID: "good", GroupName: "正常", Tiers: []catalog.Tier{{CreditInput: "5", CreditOutput: "5"}}},
	}}
	if got := lowestGroupIndex(model); got != 1 {
		t.Fatalf("NaN rate must not win lowest, got %d", got)
	}
}

// TestVendorTokenBoundaries gpt 与 o 系列只按独立词段匹配：不命中
// "flow-o1x"、"abcgptx" 这类同片段的其他名称，仍命中常见写法。
func TestVendorTokenBoundaries(t *testing.T) {
	cases := map[string]string{
		"flow-o1-pro":      "OpenAI",
		"openai/o3-mini":   "OpenAI",
		"o1":               "OpenAI",
		"flow-gpt-4o":      "OpenAI",
		"flow-o1x":         "",
		"acme-o3x":         "",
		"acme-o1.5":        "OpenAI", // '.' 不是字母数字，视为独立词段
		"abcgptx":          "",
		"glue-embed":       "",
		"text-embedding-3": "OpenAI",
	}
	for key, want := range cases {
		name, _ := VendorOf(catalog.Model{ModelKey: key, ModelName: key})
		if name != want {
			t.Fatalf("VendorOf(%q) = %q, want %q", key, name, want)
		}
	}
}

// TestCreditTrimsWhitespaceLikeParseCredit 显示与比较两侧对脏空白的处理一致。
func TestCreditTrimsWhitespaceLikeParseCredit(t *testing.T) {
	if got := credit(" 0.2 "); got != "0.20" {
		t.Fatalf("credit with spaces = %q, want 0.20", got)
	}
}
