package agentcfg

import (
	"flow-router/internal/domain/catalog"
)

const (
	qoderProviderUnit = "flow"
	qoderProviderName = "Flow Router"
	qoderTimeoutMs    = 600000
)

// qoderEfforts 是 Qoder 写入 supportedEffortLevels 时保留的档位，其余值会被它丢弃。
var qoderEfforts = []string{"low", "medium", "high", "xhigh", "max"}

func qoderModelUnit(id string) string { return qoderProviderUnit + "/" + id }

type qoderDocument struct {
	fields       map[string]any
	providers    map[string]any
	hasProviders bool
	flow         map[string]any
	hasFlow      bool
}

func parseQoderDocument(data []byte, exists bool) (qoderDocument, error) {
	doc := qoderDocument{fields: map[string]any{}, providers: map[string]any{}, flow: map[string]any{}}
	if !exists {
		return doc, nil
	}
	root, err := decodeJSONRoot(data, maxConfigBytes)
	if err != nil {
		return qoderDocument{}, errInvalidConfig
	}
	obj, ok := root.(map[string]any)
	if !ok {
		return qoderDocument{}, errInvalidConfig
	}
	if err := rejectAliasedFields(obj, "providers"); err != nil {
		return qoderDocument{}, errInvalidConfig
	}
	doc.fields = obj
	raw, hasProviders := obj["providers"]
	if !hasProviders {
		return doc, nil
	}
	providers, ok := raw.(map[string]any)
	if !ok {
		return qoderDocument{}, errInvalidConfig
	}
	doc.providers, doc.hasProviders = providers, true
	rawFlow, hasFlow := providers[qoderProviderUnit]
	if !hasFlow {
		return doc, nil
	}
	flow, ok := rawFlow.(map[string]any)
	if !ok {
		return qoderDocument{}, errInvalidConfig
	}
	if err := rejectAliasedFields(flow, "apiKey", "baseUrl", "displayName", "model", "models", "protocol"); err != nil {
		return qoderDocument{}, errInvalidConfig
	}
	if rawModels, ok := flow["models"]; ok && rawModels != nil {
		if _, ok := rawModels.([]any); !ok {
			return qoderDocument{}, errInvalidConfig
		}
	}
	doc.flow, doc.hasFlow = flow, true
	return doc, nil
}

func qoderProviderBody(flow map[string]any) map[string]any {
	body := cloneMap(flow)
	delete(body, "models")
	return body
}

func qoderModelEntry(model catalog.Model) map[string]any {
	thinking := map[string]any{"modes": []any{}, "supportsEffort": false, "supportedEffortLevels": []any{}}
	if model.SupportsReasoning {
		thinking = map[string]any{"modes": []any{"enabled"}, "supportsEffort": true, "supportedEffortLevels": stringSlice(reasoningEfforts(model, qoderEfforts))}
	}
	return map[string]any{
		"model": model.ModelKey, "displayName": model.ModelName,
		"contextWindow": model.ContextWindow, "maxOutputTokens": model.MaxOutputTokens,
		"capabilities": map[string]any{"tools": model.SupportsToolCall, "vision": model.SupportsVision, "thinking": thinking},
	}
}

func qoderModelID(entry map[string]any) (string, bool) {
	id, ok := entry["model"].(string)
	return id, ok && id != ""
}

func mergeQoder(snap targetSnapshot, origin, apiKey string, models []catalog.Model) (mergeOutput, error) {
	current := snap.files["settings.json"]
	doc, err := parseQoderDocument(current.Data, current.Exists)
	if err != nil {
		return mergeOutput{}, err
	}
	out := mergeOutput{files: map[string]targetFile{"settings.json": {}}, ownership: emptyOwnership()}

	nextFields := cloneMap(doc.fields)
	nextProviders := cloneMap(doc.providers)
	flow := cloneMap(doc.flow)
	currentModels, _ := doc.flow["models"].([]any)
	currentProviderHash := ""
	if doc.hasFlow {
		currentProviderHash = hashJSON(qoderProviderBody(doc.flow))
	}

	if len(models) > 0 {
		flow["apiKey"], flow["baseUrl"] = apiKey, origin+"/v1"
		flow["displayName"], flow["protocol"] = qoderProviderName, "openai"
		flow["firstPayloadTimeoutMs"], flow["streamIdleTimeoutMs"] = qoderTimeoutMs, qoderTimeoutMs
		flow["model"] = models[0].ModelKey
		nextProviderHash := hashJSON(qoderProviderBody(flow))
		switch {
		case !doc.hasFlow:
			out.added = append(out.added, qoderProviderUnit)
		case nextProviderHash == currentProviderHash:
		default:
			if !isUnitOwned(snap.owned, qoderProviderUnit, currentProviderHash) {
				out.conflicts = append(out.conflicts, qoderProviderUnit)
			}
			out.updated = append(out.updated, qoderProviderUnit)
		}
		out.ownership.Units[qoderProviderUnit] = nextProviderHash

		selected := make(map[string]catalog.Model, len(models))
		for _, model := range models {
			selected[model.ModelKey] = model
		}
		nextModels := make([]any, 0, len(currentModels)+len(models))
		present := make(map[string]bool, len(currentModels))
		for _, raw := range currentModels {
			entry, ok := raw.(map[string]any)
			id, hasID := qoderModelID(entry)
			if !ok || !hasID {
				nextModels = append(nextModels, raw)
				continue
			}
			present[id] = true
			unit := qoderModelUnit(id)
			currentHash := hashJSON(entry)
			model, wanted := selected[id]
			switch {
			case !wanted && isUnitOwned(snap.owned, unit, currentHash):
				out.removed = append(out.removed, unit)
			case !wanted:
				nextModels = append(nextModels, entry)
			default:
				updated := cloneMap(entry)
				for key, value := range qoderModelEntry(model) {
					updated[key] = value
				}
				nextHash := hashJSON(updated)
				if nextHash != currentHash {
					if !isUnitOwned(snap.owned, unit, currentHash) {
						out.conflicts = append(out.conflicts, unit)
					}
					out.updated = append(out.updated, unit)
				}
				nextModels = append(nextModels, updated)
				out.ownership.Units[unit] = nextHash
			}
		}
		for _, model := range models {
			if present[model.ModelKey] {
				continue
			}
			entry := qoderModelEntry(model)
			unit := qoderModelUnit(model.ModelKey)
			nextModels = append(nextModels, entry)
			out.ownership.Units[unit] = hashJSON(entry)
			out.added = append(out.added, unit)
		}
		flow["models"] = nextModels
		nextProviders[qoderProviderUnit] = flow
	} else {
		nextModels := make([]any, 0, len(currentModels))
		for _, raw := range currentModels {
			entry, ok := raw.(map[string]any)
			id, hasID := qoderModelID(entry)
			if ok && hasID && isUnitOwned(snap.owned, qoderModelUnit(id), hashJSON(entry)) {
				out.removed = append(out.removed, qoderModelUnit(id))
				continue
			}
			nextModels = append(nextModels, raw)
		}
		switch {
		case !doc.hasFlow:
		case len(nextModels) > 0:
			flow["models"] = nextModels
			if first, ok := nextModels[0].(map[string]any); ok {
				if id, hasID := qoderModelID(first); hasID {
					flow["model"] = id
				}
			}
			nextProviders[qoderProviderUnit] = flow
		case isUnitOwned(snap.owned, qoderProviderUnit, currentProviderHash):
			delete(nextProviders, qoderProviderUnit)
			out.removed = append(out.removed, qoderProviderUnit)
		default:
			nextProviders[qoderProviderUnit] = flow
		}
	}

	if len(nextProviders) > 0 || doc.hasProviders {
		nextFields["providers"] = nextProviders
	} else {
		delete(nextFields, "providers")
	}
	if !current.Exists && len(models) == 0 && len(out.added)+len(out.updated)+len(out.removed) == 0 {
		return out, nil
	}
	data, err := marshalJSONObject(nextFields)
	if err != nil {
		return mergeOutput{}, err
	}
	out.files["settings.json"] = targetFile{Data: data, Exists: true}
	return out, nil
}
