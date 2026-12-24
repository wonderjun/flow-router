package agentcfg

import (
	"slices"
	"strconv"
	"strings"

	"flow-router/internal/domain/catalog"
)

const (
	kimiProviderUnit = "flow"
	kimiModelPrefix  = "flow/"
)

// kimiEfforts 是 Kimi Code support_efforts 常用档位；default_effort 优先取 high。
var kimiEfforts = []string{"low", "medium", "high", "xhigh", "max"}

type kimiBlock struct {
	parts      []string
	start, end int // [start, end) 覆盖表头到下一个表头之前
	bodyEnd    int // 块内最后一个非空行之后（尾部空行原样保留）
}

func kimiModelUnit(alias string) string { return kimiModelPrefix + alias }

func kimiModelAlias(id string) string { return kimiModelPrefix + id }

// scanKimiBlocks 识别所有表头块；多行字符串内的行不会被当作表头。
func scanKimiBlocks(lines []string) ([]kimiBlock, error) {
	var blocks []kimiBlock
	multiBasic, multiLiteral := false, false
	for i, line := range lines {
		trimmed := strings.TrimSpace(lineBody(line))
		if multiBasic {
			if hasUnescapedTriple(trimmed, `"""`) {
				multiBasic = false
			}
			continue
		}
		if multiLiteral {
			if strings.Contains(trimmed, `'''`) {
				multiLiteral = false
			}
			continue
		}
		if isTableHeader(line) {
			parts, err := tableHeaderParts(line)
			if err != nil {
				return nil, errInvalidConfig
			}
			if len(blocks) > 0 {
				blocks[len(blocks)-1].end = i
			}
			blocks = append(blocks, kimiBlock{parts: parts, start: i, end: len(lines)})
			continue
		}
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		if eq := strings.IndexByte(lineBody(line), '='); eq >= 0 {
			basic, literal := multilineOpen(strings.TrimSpace(lineBody(line)[eq+1:]))
			multiBasic, multiLiteral = basic, literal
		}
	}
	for i := range blocks {
		blocks[i].bodyEnd = blocks[i].end
		for j := blocks[i].end - 1; j > blocks[i].start; j-- {
			if strings.TrimSpace(lineBody(lines[j])) == "" {
				blocks[i].bodyEnd = j
				continue
			}
			break
		}
	}
	return blocks, nil
}

func kimiFindBlock(blocks []kimiBlock, parts ...string) (int, error) {
	idx := -1
	for i, b := range blocks {
		if slices.Equal(b.parts, parts) {
			if idx >= 0 {
				return -1, errInvalidConfig
			}
			idx = i
		}
	}
	return idx, nil
}

// kimiBlockBodies 返回块内键值行（不含表头与尾部空行），作为单元哈希与比对基准。
func kimiBlockBodies(lines []string, block kimiBlock) []string {
	bodies := make([]string, 0, block.bodyEnd-block.start-1)
	for i := block.start + 1; i < block.bodyEnd; i++ {
		bodies = append(bodies, lineBody(lines[i]))
	}
	return bodies
}

// kimiRenderBlock 保留表头行与尾部空行，键值行按「原位替换、缺失追加、不再需要的删除」生成。
func kimiRenderBlock(lines []string, block kimiBlock, desired []string, eol string) []string {
	desiredKeys := make(map[string]string, len(desired))
	for _, body := range desired {
		key := normalizeTomlKey(strings.SplitN(body, "=", 2)[0])
		desiredKeys[key] = body
	}
	out := make([]string, 0, block.end-block.start+len(desired))
	out = append(out, lines[block.start])
	for i := block.start + 1; i < block.bodyEnd; i++ {
		body := lineBody(lines[i])
		trimmed := strings.TrimSpace(body)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			out = append(out, lines[i])
			continue
		}
		eq := strings.IndexByte(body, '=')
		if eq < 0 {
			out = append(out, lines[i])
			continue
		}
		key := normalizeTomlKey(body[:eq])
		replacement, managed := desiredKeys[key]
		if !managed {
			out = append(out, lines[i])
			continue
		}
		delete(desiredKeys, key)
		if replacement == "" {
			continue
		}
		out = append(out, replacement+inlineCommentSuffix(lines[i])+lineEndOr(lines[i], eol))
	}
	for _, body := range desired {
		if replacement, ok := desiredKeys[normalizeTomlKey(strings.SplitN(body, "=", 2)[0])]; ok && replacement != "" {
			out = append(out, body+eol)
		}
	}
	out = append(out, lines[block.bodyEnd:block.end]...)
	return out
}

// kimiHashRendered 对渲染后的块（表头 + 键值行 + 尾部空行）计算单元哈希，与下次读取时
// kimiBlockBodies 的口径一致，避免保留的未知键/行内注释让托管单元被误判为外部修改。
func kimiHashRendered(rendered []string) string {
	end := len(rendered)
	for end > 1 && strings.TrimSpace(lineBody(rendered[end-1])) == "" {
		end--
	}
	bodies := make([]string, 0, end-1)
	for _, line := range rendered[1:end] {
		bodies = append(bodies, lineBody(line))
	}
	return hashString(strings.Join(bodies, "\n"))
}

func kimiProviderBodies(origin, apiKey string) []string {
	return []string{
		`type = "openai"`,
		"base_url = " + formatTOMLString(origin+"/v1"),
		"api_key = " + formatTOMLString(apiKey),
	}
}

func kimiModelBodies(model catalog.Model) []string {
	efforts := reasoningEfforts(model, kimiEfforts)
	capabilities := make([]string, 0, 3)
	if model.SupportsReasoning {
		capabilities = append(capabilities, "thinking")
	}
	if model.SupportsVision {
		capabilities = append(capabilities, "image_in")
	}
	if model.SupportsToolCall {
		capabilities = append(capabilities, "tool_use")
	}
	caps := make([]string, 0, len(capabilities))
	for _, c := range capabilities {
		caps = append(caps, strconv.Quote(c))
	}
	bodies := []string{
		`provider = "flow"`,
		"model = " + formatTOMLString(model.ModelKey),
		"display_name = " + formatTOMLString(model.ModelName),
		"max_context_size = " + strconv.Itoa(model.ContextWindow),
		"max_output_size = " + strconv.Itoa(model.MaxOutputTokens),
		"capabilities = [" + strings.Join(caps, ", ") + "]",
	}
	if model.SupportsReasoning {
		quoted := make([]string, 0, len(efforts))
		for _, e := range efforts {
			quoted = append(quoted, strconv.Quote(e))
		}
		bodies = append(bodies, "support_efforts = ["+strings.Join(quoted, ", ")+"]", "default_effort = "+formatTOMLString(kimiDefaultEffort(efforts)))
	}
	return bodies
}

func kimiDefaultEffort(efforts []string) string {
	if slices.Contains(efforts, "high") {
		return "high"
	}
	return efforts[len(efforts)-1]
}

func mergeKimiCode(snap targetSnapshot, origin, apiKey string, models []catalog.Model) (mergeOutput, error) {
	current := snap.files["config.toml"]
	src := string(current.Data)
	lines := splitLinesKeepEnds(src)
	blocks, err := scanKimiBlocks(lines)
	if err != nil {
		return mergeOutput{}, err
	}
	eol := preferredEOL(src)
	out := mergeOutput{files: map[string]targetFile{"config.toml": {}}, ownership: emptyOwnership()}

	type edit struct {
		start, end  int
		replacement []string
	}
	var edits []edit

	providerIdx, err := kimiFindBlock(blocks, "providers", kimiProviderUnit)
	if err != nil {
		return mergeOutput{}, err
	}
	desiredProvider := kimiProviderBodies(origin, apiKey)
	providerHash := hashString(strings.Join(desiredProvider, "\n"))
	currentProviderHash, hasProvider := "", providerIdx >= 0
	if hasProvider {
		currentProviderHash = hashString(strings.Join(kimiBlockBodies(lines, blocks[providerIdx]), "\n"))
	}
	if len(models) > 0 {
		if hasProvider {
			replacement := kimiRenderBlock(lines, blocks[providerIdx], desiredProvider, eol)
			nextProviderHash := kimiHashRendered(replacement)
			if nextProviderHash != currentProviderHash {
				if !isUnitOwned(snap.owned, kimiProviderUnit, currentProviderHash) {
					out.conflicts = append(out.conflicts, kimiProviderUnit)
				}
				out.updated = append(out.updated, kimiProviderUnit)
				edits = append(edits, edit{start: blocks[providerIdx].start, end: blocks[providerIdx].end, replacement: replacement})
			}
			out.ownership.Units[kimiProviderUnit] = nextProviderHash
		} else {
			out.added = append(out.added, kimiProviderUnit)
			out.ownership.Units[kimiProviderUnit] = providerHash
		}
	} else if hasProvider && isUnitOwned(snap.owned, kimiProviderUnit, currentProviderHash) {
		// 取消全部选择且没有未托管的 flow 模型时才删除 provider 块（见下方 remaining 判定）。
		out.removed = append(out.removed, kimiProviderUnit)
	}

	remaining := false
	for _, block := range blocks {
		if len(block.parts) != 2 || block.parts[0] != "models" || !strings.HasPrefix(block.parts[1], kimiModelPrefix) {
			continue
		}
		id := strings.TrimPrefix(block.parts[1], kimiModelPrefix)
		unit := block.parts[1]
		currentHash := hashString(strings.Join(kimiBlockBodies(lines, block), "\n"))
		var wanted catalog.Model
		found := false
		for _, model := range models {
			if model.ModelKey == id {
				wanted, found = model, true
			}
		}
		if !found {
			if isUnitOwned(snap.owned, unit, currentHash) {
				edits = append(edits, edit{start: block.start, end: block.end})
				out.removed = append(out.removed, unit)
			} else {
				remaining = true
			}
			continue
		}
		desired := kimiModelBodies(wanted)
		replacement := kimiRenderBlock(lines, block, desired, eol)
		nextHash := kimiHashRendered(replacement)
		if nextHash != currentHash {
			if !isUnitOwned(snap.owned, unit, currentHash) {
				out.conflicts = append(out.conflicts, unit)
			}
			out.updated = append(out.updated, unit)
			edits = append(edits, edit{start: block.start, end: block.end, replacement: replacement})
		}
		out.ownership.Units[unit] = nextHash
		remaining = true
	}
	if len(models) == 0 && remaining {
		out.removed = slices.DeleteFunc(out.removed, func(u string) bool { return u == kimiProviderUnit })
	} else if len(models) == 0 && hasProvider && isUnitOwned(snap.owned, kimiProviderUnit, currentProviderHash) {
		edits = append(edits, edit{start: blocks[providerIdx].start, end: blocks[providerIdx].end})
	}

	slices.SortFunc(edits, func(a, b edit) int { return a.start - b.start })
	next := make([]string, 0, len(lines)+16)
	i := 0
	for _, e := range edits {
		next = append(next, lines[i:e.start]...)
		next = append(next, e.replacement...)
		i = e.end
	}
	next = append(next, lines[i:]...)

	if len(models) > 0 {
		if !hasProvider {
			next = kimiAppendBlock(next, "[providers."+kimiProviderUnit+"]", desiredProvider, eol)
		}
		for _, model := range models {
			alias := kimiModelAlias(model.ModelKey)
			idx, err := kimiFindBlock(blocks, "models", alias)
			if err != nil {
				return mergeOutput{}, err
			}
			if idx >= 0 {
				continue
			}
			bodies := kimiModelBodies(model)
			next = kimiAppendBlock(next, "[models."+formatTOMLString(alias)+"]", bodies, eol)
			out.ownership.Units[alias] = hashString(strings.Join(bodies, "\n"))
			out.added = append(out.added, alias)
		}
	}

	if !current.Exists && len(models) == 0 && len(out.added)+len(out.updated)+len(out.removed) == 0 {
		return out, nil
	}
	out.files["config.toml"] = targetFile{Data: []byte(strings.Join(next, "")), Exists: current.Exists || len(next) > 0}
	return out, nil
}

func kimiAppendBlock(lines []string, header string, bodies []string, eol string) []string {
	out := slices.Clone(lines)
	if len(out) > 0 && strings.TrimSpace(lineBody(out[len(out)-1])) != "" {
		out = append(out, eol)
	}
	out = append(out, header+eol)
	for _, body := range bodies {
		out = append(out, body+eol)
	}
	return out
}
