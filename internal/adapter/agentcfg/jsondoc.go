package agentcfg

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"strings"
)

const (
	maxConfigBytes     = 2 << 20
	maxStateBytes      = 256 << 10
	maxModelEntries    = 512
	maxAvailableModels = 4096
	maxJSONDepth       = 32
)

var (
	errInvalidConfig             = errors.New("Agent 配置格式无效或超出限制")
	errInvalidState              = errors.New("Agent 所有权状态格式无效或超出限制")
	errStateMismatch             = errors.New("Agent 所有权状态与配置不一致，已拒绝覆盖")
	errInvalidTOML               = errors.New("Codex TOML 配置格式无效或超出限制")
	errUnsupportedTomlValue      = errors.New("Codex 配置格式不受支持：根 model/model_provider 必须为单行字符串")
	errUnsupportedTomlTable      = errors.New("Codex 配置格式不受支持：TOML 表头不是合法的 dotted key")
	errUnsupportedTomlArrayTable = errors.New("Codex 配置格式不受支持：不支持 model_providers.flow 数组表形式")
)

func decodeJSONObject(data []byte, limit int) (map[string]any, error) {
	value, err := decodeJSONRoot(data, limit)
	if err != nil {
		return nil, errInvalidConfig
	}
	obj, ok := value.(map[string]any)
	if !ok {
		return nil, errInvalidConfig
	}
	return obj, nil
}

func decodeJSONRoot(data []byte, limit int) (any, error) {
	if len(data) > limit {
		return nil, errInvalidConfig
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	value, err := decodeJSONValue(dec, 0)
	if err != nil {
		return nil, errInvalidConfig
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, errInvalidConfig
	}
	return value, nil
}

func decodeJSONValue(dec *json.Decoder, depth int) (any, error) {
	if depth > maxJSONDepth {
		return nil, errInvalidConfig
	}
	token, err := dec.Token()
	if err != nil {
		return nil, err
	}
	delim, ok := token.(json.Delim)
	if !ok {
		return token, nil
	}
	switch delim {
	case '{':
		obj := make(map[string]any)
		for dec.More() {
			keyToken, err := dec.Token()
			if err != nil {
				return nil, err
			}
			key, ok := keyToken.(string)
			if !ok {
				return nil, errInvalidConfig
			}
			if _, exists := obj[key]; exists {
				return nil, errInvalidConfig
			}
			value, err := decodeJSONValue(dec, depth+1)
			if err != nil {
				return nil, err
			}
			obj[key] = value
		}
		end, err := dec.Token()
		if err != nil || end != json.Delim('}') {
			return nil, errInvalidConfig
		}
		return obj, nil
	case '[':
		items := make([]any, 0)
		for dec.More() {
			value, err := decodeJSONValue(dec, depth+1)
			if err != nil {
				return nil, err
			}
			items = append(items, value)
		}
		end, err := dec.Token()
		if err != nil || end != json.Delim(']') {
			return nil, errInvalidConfig
		}
		return items, nil
	default:
		return nil, errInvalidConfig
	}
}

func rejectAliasedFields(obj map[string]any, known ...string) error {
	for key := range obj {
		for _, field := range known {
			if strings.EqualFold(key, field) && key != field {
				return errInvalidConfig
			}
		}
	}
	return nil
}

func cloneMap(src map[string]any) map[string]any {
	out := make(map[string]any, len(src))
	for key, value := range src {
		out[key] = value
	}
	return out
}

func marshalJSONObject(obj map[string]any) ([]byte, error) {
	data, err := json.MarshalIndent(obj, "", "  ")
	if err != nil {
		return nil, errInvalidConfig
	}
	data = append(data, '\n')
	if err := limitedWrite(data, maxConfigBytes); err != nil {
		return nil, err
	}
	return data, nil
}

func sameJSON(a, b any) bool {
	left, errA := json.Marshal(a)
	right, errB := json.Marshal(b)
	return errA == nil && errB == nil && bytes.Equal(left, right)
}

func hashJSON(value any) string {
	data, err := json.Marshal(value)
	if err != nil {
		panic("agentcfg: internal JSON marshal failed")
	}
	return hashBytes(data)
}

func hashString(value string) string {
	return hashBytes([]byte(value))
}

func hashBytes(data []byte) string {
	sum := sha256.Sum256(data)
	return "sha256:" + hex.EncodeToString(sum[:])
}

func configFingerprint(data []byte, exists bool) string {
	if !exists {
		return absentConfigHash
	}
	return hashBytes(data)
}

// stripJSONC 去掉 JSONC 的行注释、块注释与尾逗号，字符串内容原样保留。只用于读取：
// 写回统一为严格 JSON，原文由 .bak 备份保留。
func stripJSONC(data []byte) []byte {
	return stripTrailingCommas(stripJSONComments(data))
}

func stripJSONComments(data []byte) []byte {
	out := make([]byte, 0, len(data))
	inString, escaped := false, false
	for i := 0; i < len(data); i++ {
		c := data[i]
		if inString {
			out = append(out, c)
			switch {
			case escaped:
				escaped = false
			case c == '\\':
				escaped = true
			case c == '"':
				inString = false
			}
			continue
		}
		switch {
		case c == '"':
			inString = true
			out = append(out, c)
		case c == '/' && i+1 < len(data) && data[i+1] == '/':
			for i+1 < len(data) && data[i+1] != '\n' {
				i++
			}
		case c == '/' && i+1 < len(data) && data[i+1] == '*':
			i += 2
			for i+1 < len(data) && !(data[i] == '*' && data[i+1] == '/') {
				i++
			}
			i++
		default:
			out = append(out, c)
		}
	}
	return out
}

func stripTrailingCommas(data []byte) []byte {
	out := make([]byte, 0, len(data))
	inString, escaped := false, false
	for i := 0; i < len(data); i++ {
		c := data[i]
		if inString {
			out = append(out, c)
			switch {
			case escaped:
				escaped = false
			case c == '\\':
				escaped = true
			case c == '"':
				inString = false
			}
			continue
		}
		if c == '"' {
			inString = true
		}
		if c == ',' {
			j := i + 1
			for j < len(data) && isJSONSpace(data[j]) {
				j++
			}
			if j < len(data) && (data[j] == '}' || data[j] == ']') {
				continue
			}
		}
		out = append(out, c)
	}
	return out
}

func isJSONSpace(b byte) bool {
	return b == ' ' || b == '\t' || b == '\n' || b == '\r'
}
