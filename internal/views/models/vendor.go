package models

import (
	"strings"

	"github.com/egoist/mygo/ui"

	"flow-router/internal/domain/catalog"
	"flow-router/internal/views/kit"
)

// vendorRule 厂商识别规则：关键字命中（小写包含）即归类，表顺序即优先级。
// 判定串同时拼接 ModelKey 与 ModelName，任一命中均可。
type vendorRule struct {
	keywords []string
	// tokens 要求独立词段匹配：命中片段前后都不能是字母或数字（如 "o1" 不命中
	// "flow-o1x"，"gpt" 不命中 "abcgptx"）。
	tokens []string
	name   string
	brand  *ui.SVG
}

// vendorRules 顺序即优先级：claude 先于 anthropic（同为 Anthropic 旗下，
// 模型系列图标优先）；kimi 先于 moonshot。
var vendorRules = []vendorRule{
	{keywords: []string{"dall-e", "whisper", "chatgpt", "text-embedding"}, tokens: []string{"gpt", "o1", "o3", "o4"}, name: "OpenAI", brand: kit.BrandOpenAI},
	{[]string{"claude"}, nil, "Claude", kit.BrandClaude},
	{[]string{"anthropic"}, nil, "Anthropic", kit.BrandAnthropic},
	{[]string{"deepseek"}, nil, "DeepSeek", kit.BrandDeepSeek},
	{[]string{"qwen", "qwq", "qvq", "通义"}, nil, "Qwen", kit.BrandQwen},
	{[]string{"gemini", "gemma"}, nil, "Gemini", kit.BrandGemini},
	{[]string{"kimi", "moonshot"}, nil, "Kimi", kit.BrandKimi},
	{[]string{"glm", "chatglm", "zhipu", "智谱"}, nil, "Zhipu", kit.BrandZhipu},
	{[]string{"minimax", "abab"}, nil, "MiniMax", kit.BrandMiniMax},
	{[]string{"grok", "xai"}, nil, "Grok", kit.BrandGrok},
	{[]string{"llama", "meta-"}, nil, "Meta", kit.BrandMeta},
	{[]string{"mistral", "mixtral", "codestral"}, nil, "Mistral", kit.BrandMistral},
}

// VendorOf 按 ModelKey 与 ModelName 的小写关键字推导模型厂商与品牌图标；
// 无命中返回 ("", nil)，视图以模型名首字符 Monogram 兜底。
func VendorOf(model catalog.Model) (name string, icon *ui.SVG) {
	haystack := strings.ToLower(model.ModelKey + " " + model.ModelName)
	for _, rule := range vendorRules {
		for _, keyword := range rule.keywords {
			if strings.Contains(haystack, keyword) {
				return rule.name, rule.brand
			}
		}
		for _, token := range rule.tokens {
			if hasToken(haystack, token) {
				return rule.name, rule.brand
			}
		}
	}
	return "", nil
}

// hasToken 判断 token 是否以独立词段出现：每次匹配的位置前后都不是字母或
// 数字。
func hasToken(haystack, token string) bool {
	for from := 0; ; {
		i := strings.Index(haystack[from:], token)
		if i < 0 {
			return false
		}
		start := from + i
		end := start + len(token)
		if !isAlnumAt(haystack, start-1) && !isAlnumAt(haystack, end) {
			return true
		}
		from = start + 1
		if from >= len(haystack) {
			return false
		}
	}
}

func isAlnumAt(s string, i int) bool {
	if i < 0 || i >= len(s) {
		return false
	}
	b := s[i]
	return b >= 'a' && b <= 'z' || b >= '0' && b <= '9'
}
