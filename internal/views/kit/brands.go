package kit

import (
	_ "embed"

	"github.com/egoist/mygo/ui"
)

// 品牌图标取自 @lobehub/icons-static-svg v1.107.0（MIT 许可证）：
// https://github.com/lobehub/lobe-icons 。仅移除 <title>/style 属性并把
// 1em 尺寸改为 24，路径数据未修改；填充色为 currentColor，由 TextColor 染色。

var (
	//go:embed icons/brands/openai.svg
	openaiSVG []byte
	//go:embed icons/brands/anthropic.svg
	anthropicSVG []byte
	//go:embed icons/brands/claude.svg
	claudeSVG []byte
	//go:embed icons/brands/deepseek.svg
	deepseekSVG []byte
	//go:embed icons/brands/qwen.svg
	qwenSVG []byte
	//go:embed icons/brands/gemini.svg
	geminiSVG []byte
	//go:embed icons/brands/kimi.svg
	kimiSVG []byte
	//go:embed icons/brands/moonshot.svg
	moonshotSVG []byte
	//go:embed icons/brands/zhipu.svg
	zhipuSVG []byte
	//go:embed icons/brands/minimax.svg
	minimaxSVG []byte
	//go:embed icons/brands/grok.svg
	grokSVG []byte
	//go:embed icons/brands/meta.svg
	metaSVG []byte
	//go:embed icons/brands/mistral.svg
	mistralSVG []byte
	//go:embed icons/brands/opencode.svg
	opencodeSVG []byte
	//go:embed icons/brands/qoder.svg
	qoderSVG []byte
	//go:embed icons/brands/workbuddy.svg
	workbuddySVG []byte
)

// 品牌图标在包初始化时解析一次（MustParseSVG：内嵌资源损坏属于程序错误）。
var (
	// BrandOpenAI OpenAI（GPT / o 系列、Codex）。
	BrandOpenAI = ui.MustParseSVG(openaiSVG)
	// BrandAnthropic Anthropic。
	BrandAnthropic = ui.MustParseSVG(anthropicSVG)
	// BrandClaude Claude 模型系列。
	BrandClaude = ui.MustParseSVG(claudeSVG)
	// BrandDeepSeek DeepSeek。
	BrandDeepSeek = ui.MustParseSVG(deepseekSVG)
	// BrandQwen 通义千问。
	BrandQwen = ui.MustParseSVG(qwenSVG)
	// BrandGemini Google Gemini。
	BrandGemini = ui.MustParseSVG(geminiSVG)
	// BrandKimi Kimi。
	BrandKimi = ui.MustParseSVG(kimiSVG)
	// BrandMoonshot 月之暗面。
	BrandMoonshot = ui.MustParseSVG(moonshotSVG)
	// BrandZhipu 智谱（GLM）。
	BrandZhipu = ui.MustParseSVG(zhipuSVG)
	// BrandMiniMax MiniMax。
	BrandMiniMax = ui.MustParseSVG(minimaxSVG)
	// BrandGrok xAI Grok。
	BrandGrok = ui.MustParseSVG(grokSVG)
	// BrandMeta Meta（Llama）。
	BrandMeta = ui.MustParseSVG(metaSVG)
	// BrandMistral Mistral。
	BrandMistral = ui.MustParseSVG(mistralSVG)
	// BrandOpenCode OpenCode。
	BrandOpenCode = ui.MustParseSVG(opencodeSVG)
	// BrandQoder Qoder。
	BrandQoder = ui.MustParseSVG(qoderSVG)
	// BrandWorkBuddy WorkBuddy。
	BrandWorkBuddy = ui.MustParseSVG(workbuddySVG)
)
