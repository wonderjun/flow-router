package apikey

import (
	"strings"
	"testing"
	"time"
)

// displayNow 对齐 vitest 固定参考时刻 2026-09-30T12:00:00。
var displayNow = time.Date(2026, time.September, 30, 12, 0, 0, 0, time.UTC)

const testAPIBase = "https://api.wangjun.fun"

func keyWith(mut func(*Key)) Key {
	k := Key{Status: StatusActive}
	mut(&k)
	return k
}

func TestIsApiKeyExpired(t *testing.T) {
	t.Run("过期时间早于当前为已过期", func(t *testing.T) {
		past := keyWith(func(k *Key) { k.ExpireAt = time.Date(2026, 9, 29, 0, 0, 0, 0, time.UTC) })
		if !IsApiKeyExpired(past, displayNow) {
			t.Fatal("past 应已过期")
		}
		future := keyWith(func(k *Key) { k.ExpireAt = time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC) })
		if IsApiKeyExpired(future, displayNow) {
			t.Fatal("future 不应过期")
		}
	})
	t.Run("零值到期时间（对应解析失败/缺省）视为未过期", func(t *testing.T) {
		if IsApiKeyExpired(Key{}, displayNow) {
			t.Fatal("零值不应过期")
		}
	})
}

func TestResolveStatus(t *testing.T) {
	t.Run("非 active 一律已吊销", func(t *testing.T) {
		k := keyWith(func(k *Key) {
			k.Status = StatusRevoked
			k.ExpireAt = time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
		})
		if got := ResolveStatus(k, displayNow); got != DisplayRevoked {
			t.Fatalf("got %q", got)
		}
	})
	t.Run("启用但过期为 expired, 正常为 active", func(t *testing.T) {
		expired := keyWith(func(k *Key) { k.ExpireAt = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC) })
		if got := ResolveStatus(expired, displayNow); got != DisplayExpired {
			t.Fatalf("got %q", got)
		}
		active := keyWith(func(k *Key) { k.ExpireAt = time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC) })
		if got := ResolveStatus(active, displayNow); got != DisplayActive {
			t.Fatalf("got %q", got)
		}
	})
}

func strPtr(s string) *string { return &s }

func TestUsagePercent(t *testing.T) {
	t.Run("有上限返回 0-100 整数百分比", func(t *testing.T) {
		cases := []struct {
			used, limit string
			want        int
		}{
			{"50", "100", 50},
			{"150", "100", 100},
			{"0.485", "0.5", 97},
			{"0", "100", 0},
		}
		for _, tc := range cases {
			k := keyWith(func(k *Key) { k.CreditUsed = tc.used; k.CreditLimit = strPtr(tc.limit) })
			got, ok := UsagePercent(k)
			if !ok || got != tc.want {
				t.Fatalf("used=%s limit=%s: got %d/%v, want %d/true", tc.used, tc.limit, got, ok, tc.want)
			}
		}
	})
	t.Run("无/非法/零上限返回 false (不限额)", func(t *testing.T) {
		cases := []Key{
			keyWith(func(k *Key) { k.CreditUsed = "50" }),                                // nil 上限
			keyWith(func(k *Key) { k.CreditUsed = "50"; k.CreditLimit = strPtr("") }),    // 空串上限
			keyWith(func(k *Key) { k.CreditUsed = "50"; k.CreditLimit = strPtr("abc") }), // 非法
			keyWith(func(k *Key) { k.CreditUsed = "50"; k.CreditLimit = strPtr("0") }),   // 零
			keyWith(func(k *Key) { k.CreditUsed = "50"; k.CreditLimit = strPtr("-5") }),  // 负数
		}
		for i, k := range cases {
			if got, ok := UsagePercent(k); ok {
				t.Fatalf("case %d: got %d/true, want false", i, got)
			}
		}
	})
}

func TestBuildOpenAIExamples(t *testing.T) {
	set := BuildExamplesAtBase(ProtocolOpenAI, "fk-demo", testAPIBase)
	for name, text := range map[string]string{
		"curl":       set.Curl,
		"python":     set.Python,
		"typescript": set.TypeScript,
		"javascript": set.JavaScript,
	} {
		if !strings.Contains(text, testAPIBase+"/v1/chat/completions") {
			t.Fatalf("%s 缺少基础地址", name)
		}
		if !strings.Contains(text, "Bearer fk-demo") {
			t.Fatalf("%s 缺少密钥插值", name)
		}
		if !strings.Contains(text, "gpt-4o") {
			t.Fatalf("%s 缺少模型名", name)
		}
		if !strings.Contains(text, "temperature") {
			t.Fatalf("%s 缺少温度参数", name)
		}
	}
	if !strings.HasPrefix(set.Curl, "curl "+testAPIBase) {
		t.Fatal("curl 示例应以 curl 命令开头")
	}
	if !strings.Contains(set.TypeScript, "await fetch(url") {
		t.Fatal("typescript 示例应为 await fetch 形态")
	}
	if !strings.Contains(set.JavaScript, ".then((response) => response.json())") {
		t.Fatal("javascript 示例应为 then 链形态")
	}
}

func TestBuildAnthropicExamples(t *testing.T) {
	set := BuildExamplesAtBase(ProtocolAnthropic, "sk-demo", testAPIBase)
	for name, text := range map[string]string{
		"curl":       set.Curl,
		"python":     set.Python,
		"typescript": set.TypeScript,
		"javascript": set.JavaScript,
	} {
		if !strings.Contains(text, testAPIBase+"/v1/messages") {
			t.Fatalf("%s 缺少基础地址", name)
		}
		if !strings.Contains(text, "x-api-key") || !strings.Contains(text, "sk-demo") {
			t.Fatalf("%s 缺少 x-api-key 插值", name)
		}
		if !strings.Contains(text, "anthropic-version: 2023-06-01") && !strings.Contains(text, "anthropic-version") {
			t.Fatalf("%s 缺少版本头", name)
		}
		if !strings.Contains(text, "claude-haiku-4-5") {
			t.Fatalf("%s 缺少模型名", name)
		}
		if strings.Contains(text, "temperature") {
			t.Fatalf("%s 不应携带 temperature", name)
		}
	}
}

func TestBuildExamplesAtBaseUsesConfiguredGateway(t *testing.T) {
	const origin = "https://gateway.example.test"
	for _, protocol := range []Protocol{ProtocolOpenAI, ProtocolAnthropic} {
		set := BuildExamplesAtBase(protocol, "YOUR_API_KEY", origin)
		if !strings.Contains(set.Curl, origin+"/v1/") {
			t.Fatalf("%s example does not use configured origin: %s", protocol, set.Curl)
		}
		if strings.Contains(set.Curl, testAPIBase) {
			t.Fatalf("%s example unexpectedly uses default origin", protocol)
		}
	}
}
