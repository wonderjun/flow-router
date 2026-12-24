package agentcfg

import (
	"encoding/json"
	"strconv"
	"strings"
)

const (
	tomlKeep = iota
	tomlSet
	tomlRemove
)

type tomlEdit struct {
	mode int
	body string
}

type tomlLayout struct {
	modelIdx    int
	providerIdx int
	rootEnd     int
	flowStart   int
	flowEnd     int
	flowFound   bool
	headerIdx   []int
}

func formatTOMLString(value string) string {
	data, _ := json.Marshal(value)
	return string(data)
}

func splitLinesKeepEnds(src string) []string {
	if src == "" {
		return nil
	}
	parts := strings.SplitAfter(src, "\n")
	if parts[len(parts)-1] == "" {
		parts = parts[:len(parts)-1]
	}
	return parts
}

func lineBody(line string) string {
	line = strings.TrimSuffix(line, "\n")
	return strings.TrimSuffix(line, "\r")
}

func lineEOL(line string) string {
	if strings.HasSuffix(line, "\r\n") {
		return "\r\n"
	}
	if strings.HasSuffix(line, "\n") {
		return "\n"
	}
	return ""
}

func lineEndOr(line, fallback string) string {
	if eol := lineEOL(line); eol != "" {
		return eol
	}
	return fallback
}

func preferredEOL(src string) string {
	if strings.Contains(src, "\r\n") {
		return "\r\n"
	}
	return "\n"
}

func headerInner(t string) (string, bool) {
	if !strings.HasPrefix(t, "[") {
		return "", false
	}
	openLen, closeSeq := 1, "]"
	if strings.HasPrefix(t, "[[") {
		openLen, closeSeq = 2, "]]"
	}
	inBasic, inLiteral, escaped := false, false, false
	for i := openLen; i < len(t); i++ {
		c := t[i]
		if escaped {
			escaped = false
			continue
		}
		if inBasic && c == '\\' {
			escaped = true
			continue
		}
		if !inLiteral && c == '"' {
			inBasic = !inBasic
			continue
		}
		if !inBasic && c == '\'' {
			inLiteral = !inLiteral
			continue
		}
		if inBasic || inLiteral {
			continue
		}
		if strings.HasPrefix(t[i:], closeSeq) {
			inner := strings.TrimSpace(t[openLen:i])
			rest := strings.TrimSpace(t[i+len(closeSeq):])
			return inner, inner != "" && (rest == "" || strings.HasPrefix(rest, "#"))
		}
	}
	return "", false
}

func isTableHeader(line string) bool {
	_, ok := headerInner(strings.TrimSpace(lineBody(line)))
	return ok
}

func tableHeaderName(line string) string {
	parts, err := tableHeaderParts(line)
	if err != nil {
		return ""
	}
	return strings.Join(parts, ".")
}

func tableHeaderParts(line string) ([]string, error) {
	inner, ok := headerInner(strings.TrimSpace(lineBody(line)))
	if !ok {
		return nil, errUnsupportedTomlTable
	}
	return parseDottedTableKey(inner)
}

func parseDottedTableKey(inner string) ([]string, error) {
	rest := strings.TrimSpace(inner)
	if rest == "" {
		return nil, errUnsupportedTomlTable
	}
	var parts []string
	for {
		rest = strings.TrimLeft(rest, " \t")
		if rest == "" {
			return nil, errUnsupportedTomlTable
		}
		var part string
		switch rest[0] {
		case '"':
			end := -1
			for i := 1; i < len(rest); i++ {
				if rest[i] == '\\' {
					i++
					continue
				}
				if rest[i] == '"' {
					end = i
					break
				}
			}
			if end < 0 {
				return nil, errUnsupportedTomlTable
			}
			unquoted, err := strconv.Unquote(rest[:end+1])
			if err != nil {
				return nil, errUnsupportedTomlTable
			}
			part = unquoted
			rest = rest[end+1:]
		case '\'':
			end := strings.IndexByte(rest[1:], '\'')
			if end < 0 {
				return nil, errUnsupportedTomlTable
			}
			part = rest[1 : end+1]
			rest = rest[end+2:]
		default:
			i := 0
			for i < len(rest) && isBareTomlKeyByte(rest[i]) {
				i++
			}
			if i == 0 {
				return nil, errUnsupportedTomlTable
			}
			part = rest[:i]
			rest = rest[i:]
		}
		parts = append(parts, part)
		rest = strings.TrimLeft(rest, " \t")
		if rest == "" {
			return parts, nil
		}
		if rest[0] != '.' {
			return nil, errUnsupportedTomlTable
		}
		rest = rest[1:]
	}
}

func isBareTomlKeyByte(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || b == '_' || b == '-'
}

func normalizeTomlKey(raw string) string {
	raw = strings.TrimSpace(raw)
	if len(raw) >= 2 && ((raw[0] == '"' && raw[len(raw)-1] == '"') || (raw[0] == '\'' && raw[len(raw)-1] == '\'')) {
		if raw[0] == '"' {
			if unquoted, err := strconv.Unquote(raw); err == nil {
				return unquoted
			}
		}
		return raw[1 : len(raw)-1]
	}
	return raw
}

func hasUnescapedTriple(s, delim string) bool {
	for idx := 0; idx+3 <= len(s); {
		rel := strings.Index(s[idx:], delim)
		if rel < 0 {
			return false
		}
		pos := idx + rel
		backslashes := 0
		for p := pos - 1; p >= 0 && s[p] == '\\'; p-- {
			backslashes++
		}
		if backslashes%2 == 0 {
			return true
		}
		idx = pos + 3
	}
	return false
}

func multilineOpen(rhs string) (basic, literal bool) {
	if strings.HasPrefix(rhs, `"""`) && !hasUnescapedTriple(rhs[3:], `"""`) {
		return true, false
	}
	if strings.HasPrefix(rhs, `'''`) && !strings.Contains(rhs[3:], `'''`) {
		return false, true
	}
	return false, false
}

func scanTomlLayout(lines []string) (tomlLayout, error) {
	layout := tomlLayout{modelIdx: -1, providerIdx: -1, rootEnd: len(lines), flowStart: -1}
	inRoot, multiBasic, multiLiteral := true, false, false
	for i, line := range lines {
		body := lineBody(line)
		trimmed := strings.TrimSpace(body)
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
				return tomlLayout{}, errUnsupportedTomlTable
			}
			layout.headerIdx = append(layout.headerIdx, i)
			if inRoot {
				layout.rootEnd = i
				inRoot = false
			}
			isArrayTable := strings.HasPrefix(strings.TrimSpace(lineBody(line)), "[[")
			if len(parts) == 2 && parts[0] == "model_providers" && parts[1] == "flow" {
				// 数组表形式（[[model_providers.flow]]）与普通表互斥；继续只会
				// 追加第二张表产出非法 TOML，直接拒绝。
				if isArrayTable {
					return tomlLayout{}, errUnsupportedTomlArrayTable
				}
				if layout.flowFound {
					return tomlLayout{}, errInvalidTOML
				}
				layout.flowFound = true
				layout.flowStart = i
			}
			continue
		}
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		eq := strings.IndexByte(body, '=')
		if eq < 0 {
			continue
		}
		rhs := strings.TrimSpace(body[eq+1:])
		if inRoot {
			switch normalizeTomlKey(body[:eq]) {
			case "model":
				if layout.modelIdx >= 0 {
					return layout, errInvalidTOML
				}
				layout.modelIdx = i
			case "model_provider":
				if layout.providerIdx >= 0 {
					return layout, errInvalidTOML
				}
				layout.providerIdx = i
			}
		}
		basic, literal := multilineOpen(rhs)
		multiBasic, multiLiteral = basic, literal
	}

	if layout.flowFound {
		nextHeader := len(lines)
		for _, h := range layout.headerIdx {
			if h > layout.flowStart {
				nextHeader = h
				break
			}
		}
		end := layout.flowStart + 1
		for i := layout.flowStart + 1; i < nextHeader; i++ {
			trimmed := strings.TrimSpace(lineBody(lines[i]))
			if trimmed != "" && !strings.HasPrefix(trimmed, "#") {
				end = i + 1
			}
		}
		layout.flowEnd = end
	}
	return layout, nil
}

func tomlStringValueFromLine(line string) (string, bool) {
	body := lineBody(line)
	eq := strings.IndexByte(body, '=')
	if eq < 0 {
		return "", false
	}
	rhs := strings.TrimSpace(body[eq+1:])
	if rhs == "" || strings.HasPrefix(rhs, `"""`) || strings.HasPrefix(rhs, `'''`) {
		return "", false
	}
	if rhs[0] == '\'' {
		end := strings.IndexByte(rhs[1:], '\'')
		if end < 0 {
			return "", false
		}
		rest := strings.TrimSpace(rhs[end+2:])
		if rest != "" && !strings.HasPrefix(rest, "#") {
			return "", false
		}
		return rhs[1 : end+1], true
	}
	if rhs[0] != '"' {
		return "", false
	}
	for i := 1; i < len(rhs); i++ {
		if rhs[i] == '\\' {
			i++
			continue
		}
		if rhs[i] == '"' {
			rest := strings.TrimSpace(rhs[i+1:])
			if rest != "" && !strings.HasPrefix(rest, "#") {
				return "", false
			}
			value, err := strconv.Unquote(rhs[:i+1])
			return value, err == nil
		}
	}
	return "", false
}

func flowTableBodies(origin string) []string {
	return []string{
		"[model_providers.flow]",
		"name = " + formatTOMLString("Flow Router"),
		"base_url = " + formatTOMLString(origin+"/v1"),
		"wire_api = " + formatTOMLString("chat"),
		"env_key = " + formatTOMLString("OPENAI_API_KEY"),
		"requires_openai_auth = false",
	}
}

func flowTableLines(origin, eol string) []string {
	bodies := flowTableBodies(origin)
	out := make([]string, 0, len(bodies))
	for _, body := range bodies {
		out = append(out, body+eol)
	}
	return out
}

func applyTOMLEdits(lines []string, layout tomlLayout, model, provider tomlEdit, origin string, table tomlEdit, eol string) string {
	insertAt := layout.rootEnd
	for insertAt > 0 && strings.TrimSpace(lineBody(lines[insertAt-1])) == "" {
		insertAt--
	}
	var rootInserts []string
	if layout.modelIdx < 0 && model.mode == tomlSet {
		rootInserts = append(rootInserts, model.body+eol)
	}
	if layout.providerIdx < 0 && provider.mode == tomlSet {
		rootInserts = append(rootInserts, provider.body+eol)
	}

	out := make([]string, 0, len(lines)+len(rootInserts)+8)
	for i := 0; i < len(lines); i++ {
		if i == insertAt && len(rootInserts) > 0 {
			out = append(out, rootInserts...)
		}
		if layout.flowFound && i == layout.flowStart {
			switch table.mode {
			case tomlKeep:
				out = append(out, lines[layout.flowStart:layout.flowEnd]...)
			case tomlSet:
				out = append(out, flowTableLines(origin, eol)...)
			}
			i = layout.flowEnd - 1
			continue
		}
		if i == layout.modelIdx {
			switch model.mode {
			case tomlKeep:
				out = append(out, lines[i])
			case tomlSet:
				out = append(out, model.body+lineEndOr(lines[i], eol))
			}
			continue
		}
		if i == layout.providerIdx {
			switch provider.mode {
			case tomlKeep:
				out = append(out, lines[i])
			case tomlSet:
				out = append(out, provider.body+lineEndOr(lines[i], eol))
			}
			continue
		}
		out = append(out, lines[i])
	}
	if insertAt == len(lines) && len(rootInserts) > 0 {
		out = append(out, rootInserts...)
	}
	if !layout.flowFound && table.mode == tomlSet {
		if len(out) > 0 && strings.TrimSpace(lineBody(out[len(out)-1])) != "" {
			out = append(out, eol)
		}
		out = append(out, flowTableLines(origin, eol)...)
	}

	var b strings.Builder
	for i, line := range out {
		b.WriteString(line)
		if i < len(out)-1 && lineEOL(line) == "" {
			b.WriteString(eol)
		}
	}
	return b.String()
}

// inlineCommentSuffix 提取赋值行中字符串字面量之外的行内 # 注释及前导空白。
func inlineCommentSuffix(line string) string {
	body := lineBody(line)
	inBasic, inLiteral, escaped := false, false, false
	for i := 0; i < len(body); i++ {
		c := body[i]
		if escaped {
			escaped = false
			continue
		}
		if inBasic && c == '\\' {
			escaped = true
			continue
		}
		if !inLiteral && c == '"' {
			inBasic = !inBasic
			continue
		}
		if !inBasic && c == '\'' {
			inLiteral = !inLiteral
			continue
		}
		if inBasic || inLiteral || c != '#' {
			continue
		}
		j := i
		for j > 0 && (body[j-1] == ' ' || body[j-1] == '\t') {
			j--
		}
		ws := body[j:i]
		if ws == "" {
			ws = " "
		}
		return ws + body[i:]
	}
	return ""
}
