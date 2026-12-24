package agentcfg

import (
	"bytes"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"

	"flow-router/internal/domain/catalog"
)

const (
	minimaxProviderUnit = "flow"
	minimaxProviderName = "Flow Router"
)

var minimaxManagedKeys = []string{"name", "kind", "enabled", "api", "options", "models"}
var minimaxModelKeys = []string{"name", "enabled", "limit", "modalities", "reasoning", "thinking"}

func minimaxModelUnit(id string) string { return minimaxProviderUnit + "/" + id }

func yamlStr(value string) *yaml.Node {
	return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: value}
}
func yamlBool(value bool) *yaml.Node {
	return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!bool", Value: strconv.FormatBool(value)}
}
func yamlInt(value int) *yaml.Node {
	return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!int", Value: strconv.Itoa(value)}
}
func yamlMapNew(pairs ...*yaml.Node) *yaml.Node {
	return &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map", Content: pairs}
}
func yamlSeq(values []string) *yaml.Node {
	node := &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq"}
	for _, v := range values {
		node.Content = append(node.Content, yamlStr(v))
	}
	return node
}

func yamlGet(m *yaml.Node, key string) *yaml.Node {
	if m == nil || m.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			return m.Content[i+1]
		}
	}
	return nil
}

func yamlSet(m *yaml.Node, key string, value *yaml.Node) {
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			m.Content[i+1] = value
			return
		}
	}
	m.Content = append(m.Content, yamlStr(key), value)
}

func yamlDelete(m *yaml.Node, key string) {
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			m.Content = append(m.Content[:i], m.Content[i+2:]...)
			return
		}
	}
}

func yamlKeys(m *yaml.Node) []string {
	keys := make([]string, 0, len(m.Content)/2)
	for i := 0; i+1 < len(m.Content); i += 2 {
		keys = append(keys, m.Content[i].Value)
	}
	return keys
}

// yamlRejectAmbiguous 拒绝重复键与仅大小写不同的已知字段别名。
func yamlRejectAmbiguous(m *yaml.Node, known ...string) error {
	seen := map[string]bool{}
	for _, key := range yamlKeys(m) {
		if seen[key] {
			return errInvalidConfig
		}
		seen[key] = true
		for _, field := range known {
			if key != field && strings.EqualFold(key, field) {
				return errInvalidConfig
			}
		}
	}
	return nil
}

func yamlDecode(node *yaml.Node) (any, error) {
	var value any
	if err := node.Decode(&value); err != nil {
		return nil, errInvalidConfig
	}
	return value, nil
}

// yamlHash 计算节点内容哈希；解码失败（含嵌套重复键）时 fail-closed，避免所有坏条目同哈希。
func yamlHash(node *yaml.Node) (string, error) {
	value, err := yamlDecode(node)
	if err != nil {
		return "", err
	}
	return hashJSON(value), nil
}

func minimaxProviderHash(flow *yaml.Node) (string, error) {
	value, err := yamlDecode(flow)
	if err != nil {
		return "", err
	}
	provider, _ := value.(map[string]any)
	delete(provider, "models")
	return hashJSON(provider), nil
}

type minimaxDocument struct {
	root      *yaml.Node
	custom    *yaml.Node
	hasCustom bool
	flow      *yaml.Node
	hasFlow   bool
}

func parseMiniMaxDocument(data []byte, exists bool) (minimaxDocument, error) {
	doc := minimaxDocument{}
	if !exists || len(bytes.TrimSpace(data)) == 0 {
		return doc, nil
	}
	var root yaml.Node
	if err := yaml.Unmarshal(data, &root); err != nil {
		return minimaxDocument{}, errInvalidConfig
	}
	if len(root.Content) == 0 {
		return doc, nil
	}
	body := root.Content[0]
	if body.Kind != yaml.MappingNode {
		return minimaxDocument{}, errInvalidConfig
	}
	if err := yamlRejectAmbiguous(body, "custom_provider"); err != nil {
		return minimaxDocument{}, err
	}
	doc.root = body
	if custom := yamlGet(body, "custom_provider"); custom != nil {
		if custom.Kind != yaml.MappingNode {
			return minimaxDocument{}, errInvalidConfig
		}
		doc.custom, doc.hasCustom = custom, true
		if flow := yamlGet(custom, minimaxProviderUnit); flow != nil {
			if flow.Kind != yaml.MappingNode {
				return minimaxDocument{}, errInvalidConfig
			}
			if err := yamlRejectAmbiguous(flow, minimaxManagedKeys...); err != nil {
				return minimaxDocument{}, err
			}
			for _, key := range []string{"options", "models"} {
				node := yamlGet(flow, key)
				if node == nil {
					continue
				}
				if node.Kind != yaml.MappingNode {
					return minimaxDocument{}, errInvalidConfig
				}
				if err := yamlRejectAmbiguous(node, minimaxModelKeys...); err != nil {
					return minimaxDocument{}, err
				}
			}
			if models := yamlGet(flow, "models"); models != nil {
				for _, id := range yamlKeys(models) {
					entry := yamlGet(models, id)
					if entry.Kind != yaml.MappingNode {
						continue
					}
					if err := yamlRejectAmbiguous(entry, minimaxModelKeys...); err != nil {
						return minimaxDocument{}, err
					}
					if _, err := yamlHash(entry); err != nil {
						return minimaxDocument{}, err
					}
				}
			}
			doc.flow, doc.hasFlow = flow, true
		}
	}
	return doc, nil
}

func minimaxApplyModel(entry *yaml.Node, model catalog.Model) *yaml.Node {
	updated := entry
	if updated == nil || updated.Kind != yaml.MappingNode {
		updated = yamlMapNew()
	}
	yamlSet(updated, "name", yamlStr(model.ModelName))
	yamlSet(updated, "enabled", yamlBool(true))
	limit := yamlGet(updated, "limit")
	if limit == nil || limit.Kind != yaml.MappingNode {
		limit = yamlMapNew()
		yamlSet(updated, "limit", limit)
	}
	yamlSet(limit, "context", yamlInt(model.ContextWindow))
	yamlSet(limit, "output", yamlInt(model.MaxOutputTokens))
	modalities := yamlGet(updated, "modalities")
	if modalities == nil || modalities.Kind != yaml.MappingNode {
		modalities = yamlMapNew()
		yamlSet(updated, "modalities", modalities)
	}
	input := []string{"text"}
	if model.SupportsVision {
		input = append(input, "image")
	}
	yamlSet(modalities, "input", yamlSeq(input))
	yamlSet(modalities, "output", yamlSeq([]string{"text"}))
	if model.SupportsReasoning {
		yamlSet(updated, "reasoning", yamlBool(true))
		thinking := yamlGet(updated, "thinking")
		if thinking == nil || thinking.Kind != yaml.MappingNode {
			thinking = yamlMapNew()
			yamlSet(updated, "thinking", thinking)
		}
		yamlSet(thinking, "effortOptions", yamlSeq(reasoningEfforts(model, nil)))
	} else {
		yamlDelete(updated, "reasoning")
		yamlDelete(updated, "thinking")
	}
	return updated
}

func mergeMiniMax(snap targetSnapshot, origin, apiKey string, models []catalog.Model) (mergeOutput, error) {
	current := snap.files["config.yaml"]
	doc, err := parseMiniMaxDocument(current.Data, current.Exists)
	if err != nil {
		return mergeOutput{}, err
	}
	out := mergeOutput{files: map[string]targetFile{"config.yaml": {}}, ownership: emptyOwnership()}

	root := doc.root
	if root == nil {
		root = yamlMapNew()
	}
	custom, hasCustom := doc.custom, doc.hasCustom
	flow, hasFlow := doc.flow, doc.hasFlow
	currentProviderHash := ""
	if hasFlow {
		if currentProviderHash, err = minimaxProviderHash(flow); err != nil {
			return mergeOutput{}, err
		}
	}

	if len(models) > 0 {
		if !hasCustom {
			custom = yamlMapNew()
			yamlSet(root, "custom_provider", custom)
		}
		if !hasFlow {
			flow = yamlMapNew()
			yamlSet(custom, minimaxProviderUnit, flow)
		}
		yamlSet(flow, "name", yamlStr(minimaxProviderName))
		yamlSet(flow, "kind", yamlStr("custom"))
		yamlSet(flow, "enabled", yamlBool(true))
		yamlSet(flow, "api", yamlStr("openai-completions"))
		options := yamlGet(flow, "options")
		if options == nil {
			options = yamlMapNew()
			yamlSet(flow, "options", options)
		}
		yamlSet(options, "baseURL", yamlStr(origin+"/v1"))
		yamlSet(options, "apiKey", yamlStr(apiKey))
		nextProviderHash, err := minimaxProviderHash(flow)
		if err != nil {
			return mergeOutput{}, err
		}
		switch {
		case !hasFlow:
			out.added = append(out.added, minimaxProviderUnit)
		case nextProviderHash != currentProviderHash:
			if !isUnitOwned(snap.owned, minimaxProviderUnit, currentProviderHash) {
				out.conflicts = append(out.conflicts, minimaxProviderUnit)
			}
			out.updated = append(out.updated, minimaxProviderUnit)
		}
		out.ownership.Units[minimaxProviderUnit] = nextProviderHash

		modelsNode := yamlGet(flow, "models")
		if modelsNode == nil {
			modelsNode = yamlMapNew()
			yamlSet(flow, "models", modelsNode)
		}
		selected := make(map[string]catalog.Model, len(models))
		for _, model := range models {
			selected[model.ModelKey] = model
		}
		present := map[string]bool{}
		for _, id := range yamlKeys(modelsNode) {
			entry := yamlGet(modelsNode, id)
			present[id] = true
			unit := minimaxModelUnit(id)
			currentHash, err := yamlHash(entry)
			if err != nil {
				return mergeOutput{}, err
			}
			model, wanted := selected[id]
			if !wanted {
				if isUnitOwned(snap.owned, unit, currentHash) {
					yamlDelete(modelsNode, id)
					out.removed = append(out.removed, unit)
				}
				continue
			}
			updated := minimaxApplyModel(entry, model)
			yamlSet(modelsNode, id, updated)
			nextHash, err := yamlHash(updated)
			if err != nil {
				return mergeOutput{}, err
			}
			if nextHash != currentHash {
				if !isUnitOwned(snap.owned, unit, currentHash) {
					out.conflicts = append(out.conflicts, unit)
				}
				out.updated = append(out.updated, unit)
			}
			out.ownership.Units[unit] = nextHash
		}
		for _, model := range models {
			if present[model.ModelKey] {
				continue
			}
			entry := minimaxApplyModel(nil, model)
			yamlSet(modelsNode, model.ModelKey, entry)
			unit := minimaxModelUnit(model.ModelKey)
			hash, err := yamlHash(entry)
			if err != nil {
				return mergeOutput{}, err
			}
			out.ownership.Units[unit] = hash
			out.added = append(out.added, unit)
		}
	} else if hasFlow {
		modelsNode := yamlGet(flow, "models")
		remaining := 0
		for _, id := range yamlKeys(modelsNode) {
			unit := minimaxModelUnit(id)
			hash, err := yamlHash(yamlGet(modelsNode, id))
			if err != nil {
				return mergeOutput{}, err
			}
			if isUnitOwned(snap.owned, unit, hash) {
				yamlDelete(modelsNode, id)
				out.removed = append(out.removed, unit)
				continue
			}
			remaining++
		}
		if remaining == 0 && isUnitOwned(snap.owned, minimaxProviderUnit, currentProviderHash) {
			yamlDelete(custom, minimaxProviderUnit)
			out.removed = append(out.removed, minimaxProviderUnit)
		}
	}

	if !current.Exists && len(models) == 0 && len(out.added)+len(out.updated)+len(out.removed) == 0 {
		return out, nil
	}
	var buf bytes.Buffer
	encoder := yaml.NewEncoder(&buf)
	encoder.SetIndent(2)
	if err := encoder.Encode(&yaml.Node{Kind: yaml.DocumentNode, Content: []*yaml.Node{root}}); err != nil {
		return mergeOutput{}, err
	}
	encoder.Close()
	out.files["config.yaml"] = targetFile{Data: buf.Bytes(), Exists: true}
	return out, nil
}
