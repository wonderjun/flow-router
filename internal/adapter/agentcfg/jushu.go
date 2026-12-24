package agentcfg

import (
	"flow-router/internal/domain/catalog"
)

const jushuProviderUnit = "flow"

type jushuDocument struct {
	fields       map[string]any
	providers    map[string]any
	hasProviders bool
}

func parseJushuDocument(data []byte, exists bool) (jushuDocument, error) {
	doc := jushuDocument{fields: map[string]any{}, providers: map[string]any{}}
	if !exists {
		return doc, nil
	}
	obj, err := decodeJSONObject(data, maxConfigBytes)
	if err != nil {
		return jushuDocument{}, errInvalidConfig
	}
	if err := rejectAliasedFields(obj, "providers"); err != nil {
		return jushuDocument{}, errInvalidConfig
	}
	doc.fields = obj
	if raw, ok := obj["providers"]; ok {
		providers, ok := raw.(map[string]any)
		if !ok {
			return jushuDocument{}, errInvalidConfig
		}
		doc.providers = providers
		doc.hasProviders = true
	}
	if raw, ok := doc.providers["flow"]; ok {
		flow, ok := raw.(map[string]any)
		if !ok {
			return jushuDocument{}, errInvalidConfig
		}
		if err := rejectAliasedFields(flow, "name", "baseUrl", "apiKey", "api", "models"); err != nil {
			return jushuDocument{}, errInvalidConfig
		}
	}
	return doc, nil
}

func jushuSupportEfforts(m catalog.Model) []string {
	efforts := make([]string, 0)
	if levels, ok := m.ReasoningConfig["levels"].([]any); ok {
		for _, raw := range levels {
			level, ok := raw.(map[string]any)
			if !ok {
				continue
			}
			key, ok := level["key"].(string)
			if !ok || key == "" {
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

func jushuDesiredProvider(origin, apiKey string, models []catalog.Model) map[string]any {
	items := make([]any, 0, len(models))
	for _, m := range models {
		capabilities := make([]any, 0, 3)
		if m.SupportsReasoning {
			capabilities = append(capabilities, "thinking")
		}
		if m.SupportsToolCall {
			capabilities = append(capabilities, "tool_use")
		}
		if m.SupportsVision {
			capabilities = append(capabilities, "image_in")
		}
		items = append(items, map[string]any{
			"id":             m.ModelKey,
			"contextWindow":  m.ContextWindow,
			"maxTokens":      m.MaxOutputTokens,
			"capabilities":   capabilities,
			"supportEfforts": jushuSupportEfforts(m),
		})
	}
	return map[string]any{
		"name":    "Flow Router",
		"baseUrl": origin + "/v1",
		"apiKey":  apiKey,
		"api":     "openai-completions",
		"models":  items,
	}
}

func mergeJushu(snap targetSnapshot, origin, apiKey string, models []catalog.Model) (mergeOutput, error) {
	current := snap.files["models.json"]
	doc, err := parseJushuDocument(current.Data, current.Exists)
	if err != nil {
		return mergeOutput{}, err
	}
	out := mergeOutput{
		files:     make(map[string]targetFile, 1),
		ownership: emptyOwnership(),
	}
	nextFields := cloneMap(doc.fields)
	nextProviders := make(map[string]any, len(doc.providers)+1)
	for name, value := range doc.providers {
		nextProviders[name] = value
	}

	flowRaw, hasFlow := doc.providers["flow"]
	curFlowHash := ""
	if hasFlow {
		curFlowHash = hashJSON(flowRaw)
	}

	if len(models) > 0 {
		desiredFields := jushuDesiredProvider(origin, apiKey, models)
		updatedFlow := map[string]any{}
		if hasFlow {
			updatedFlow = cloneMap(flowRaw.(map[string]any))
		}
		for key, value := range desiredFields {
			updatedFlow[key] = value
		}
		switch {
		case !hasFlow:
			out.added = append(out.added, jushuProviderUnit)
			nextProviders["flow"] = updatedFlow
			out.ownership.Units[jushuProviderUnit] = hashJSON(updatedFlow)
		case sameJSON(flowRaw, updatedFlow):
			nextProviders["flow"] = updatedFlow
			out.ownership.Units[jushuProviderUnit] = curFlowHash
		default:
			if !isUnitOwned(snap.owned, jushuProviderUnit, curFlowHash) {
				out.conflicts = append(out.conflicts, jushuProviderUnit)
			}
			out.updated = append(out.updated, jushuProviderUnit)
			nextProviders["flow"] = updatedFlow
			out.ownership.Units[jushuProviderUnit] = hashJSON(updatedFlow)
		}
	} else {
		if hasFlow && isUnitOwned(snap.owned, jushuProviderUnit, curFlowHash) {
			delete(nextProviders, "flow")
			out.removed = append(out.removed, jushuProviderUnit)
		}
	}

	if len(nextProviders) > 0 || doc.hasProviders {
		nextFields["providers"] = nextProviders
	} else {
		delete(nextFields, "providers")
	}
	if !current.Exists && len(models) == 0 && len(out.added)+len(out.updated)+len(out.removed) == 0 {
		out.files["models.json"] = targetFile{}
		return out, nil
	}
	data, err := marshalJSONObject(nextFields)
	if err != nil {
		return mergeOutput{}, err
	}
	out.files["models.json"] = targetFile{Data: data, Exists: true}
	return out, nil
}
