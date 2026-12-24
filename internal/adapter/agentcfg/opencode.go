package agentcfg

import (
	"flow-router/internal/domain/catalog"
)

const (
	opencodeProviderUnit = "flow"
	opencodeProviderName = "Flow Router"
)

func openCodeFile(files map[string]targetFile) (string, targetFile) {
	if files["opencode.json"].Exists || !files["opencode.jsonc"].Exists {
		return "opencode.json", files["opencode.json"]
	}
	return "opencode.jsonc", files["opencode.jsonc"]
}

func openCodeModelUnit(id string) string { return opencodeProviderUnit + "/" + id }

type openCodeDocument struct {
	fields       map[string]any
	providers    map[string]any
	hasProviders bool
	flow         map[string]any
	hasFlow      bool
}

func parseOpenCodeDocument(data []byte, exists bool) (openCodeDocument, error) {
	doc := openCodeDocument{fields: map[string]any{}, providers: map[string]any{}, flow: map[string]any{}}
	if !exists {
		return doc, nil
	}
	root, err := decodeJSONRoot(stripJSONC(data), maxConfigBytes)
	if err != nil {
		return openCodeDocument{}, errInvalidConfig
	}
	obj, ok := root.(map[string]any)
	if !ok {
		return openCodeDocument{}, errInvalidConfig
	}
	if err := rejectAliasedFields(obj, "providers"); err != nil {
		return openCodeDocument{}, errInvalidConfig
	}
	doc.fields = obj
	raw, hasProviders := obj["providers"]
	if !hasProviders {
		return doc, nil
	}
	providers, ok := raw.(map[string]any)
	if !ok {
		return openCodeDocument{}, errInvalidConfig
	}
	doc.providers, doc.hasProviders = providers, true
	rawFlow, hasFlow := providers[opencodeProviderUnit]
	if !hasFlow {
		return doc, nil
	}
	flow, ok := rawFlow.(map[string]any)
	if !ok {
		return openCodeDocument{}, errInvalidConfig
	}
	if err := rejectAliasedFields(flow, "name", "settings", "models"); err != nil {
		return openCodeDocument{}, errInvalidConfig
	}
	if rawModels, ok := flow["models"]; ok && rawModels != nil {
		if _, ok := rawModels.(map[string]any); !ok {
			return openCodeDocument{}, errInvalidConfig
		}
	}
	doc.flow, doc.hasFlow = flow, true
	return doc, nil
}

func openCodeProviderBody(flow map[string]any) map[string]any {
	body := cloneMap(flow)
	delete(body, "models")
	return body
}

func openCodeFlowModels(flow map[string]any) map[string]any {
	models, _ := flow["models"].(map[string]any)
	if models == nil {
		return map[string]any{}
	}
	return models
}

func openCodeModelEntry(model catalog.Model) map[string]any {
	return map[string]any{
		"name":  model.ModelName,
		"limit": map[string]any{"context": model.ContextWindow, "output": model.MaxOutputTokens},
	}
}

func mergeOpenCode(snap targetSnapshot, origin, apiKey string, models []catalog.Model) (mergeOutput, error) {
	name, current := openCodeFile(snap.files)
	doc, err := parseOpenCodeDocument(current.Data, current.Exists)
	if err != nil {
		return mergeOutput{}, err
	}
	out := mergeOutput{files: map[string]targetFile{}, ownership: emptyOwnership()}
	for _, fileName := range []string{"opencode.json", "opencode.jsonc"} {
		out.files[fileName] = targetFile{}
	}

	nextFields := cloneMap(doc.fields)
	nextProviders := cloneMap(doc.providers)
	flow := cloneMap(doc.flow)
	currentModels := openCodeFlowModels(doc.flow)
	currentProviderHash := ""
	if doc.hasFlow {
		currentProviderHash = hashJSON(openCodeProviderBody(doc.flow))
	}

	if len(models) > 0 {
		settings, _ := flow["settings"].(map[string]any)
		if settings == nil {
			settings = map[string]any{}
		}
		settings = cloneMap(settings)
		settings["baseURL"], settings["apiKey"] = origin+"/v1", apiKey
		flow["name"], flow["settings"] = opencodeProviderName, settings
		nextProviderHash := hashJSON(openCodeProviderBody(flow))
		switch {
		case !doc.hasFlow:
			out.added = append(out.added, opencodeProviderUnit)
		case nextProviderHash == currentProviderHash:
		default:
			if !isUnitOwned(snap.owned, opencodeProviderUnit, currentProviderHash) {
				out.conflicts = append(out.conflicts, opencodeProviderUnit)
			}
			out.updated = append(out.updated, opencodeProviderUnit)
		}
		out.ownership.Units[opencodeProviderUnit] = nextProviderHash

		nextModels := make(map[string]any, len(currentModels)+len(models))
		selected := make(map[string]catalog.Model, len(models))
		for _, model := range models {
			selected[model.ModelKey] = model
		}
		for id, raw := range currentModels {
			entry, ok := raw.(map[string]any)
			if !ok {
				return mergeOutput{}, errInvalidConfig
			}
			unit := openCodeModelUnit(id)
			currentHash := hashJSON(entry)
			model, wanted := selected[id]
			if !wanted {
				if isUnitOwned(snap.owned, unit, currentHash) {
					out.removed = append(out.removed, unit)
				} else {
					nextModels[id] = entry
				}
				continue
			}
			updated := cloneMap(entry)
			for key, value := range openCodeModelEntry(model) {
				updated[key] = value
			}
			nextHash := hashJSON(updated)
			if nextHash != currentHash {
				if !isUnitOwned(snap.owned, unit, currentHash) {
					out.conflicts = append(out.conflicts, unit)
				}
				out.updated = append(out.updated, unit)
			}
			nextModels[id] = updated
			out.ownership.Units[unit] = nextHash
		}
		for _, model := range models {
			if _, exists := currentModels[model.ModelKey]; exists {
				continue
			}
			entry := openCodeModelEntry(model)
			unit := openCodeModelUnit(model.ModelKey)
			nextModels[model.ModelKey] = entry
			out.ownership.Units[unit] = hashJSON(entry)
			out.added = append(out.added, unit)
		}
		flow["models"] = nextModels
		nextProviders[opencodeProviderUnit] = flow
	} else {
		nextModels := make(map[string]any, len(currentModels))
		for id, raw := range currentModels {
			unit := openCodeModelUnit(id)
			if isUnitOwned(snap.owned, unit, hashJSON(raw)) {
				out.removed = append(out.removed, unit)
				continue
			}
			nextModels[id] = raw
		}
		switch {
		case !doc.hasFlow:
		case len(nextModels) > 0:
			flow["models"] = nextModels
			nextProviders[opencodeProviderUnit] = flow
		case isUnitOwned(snap.owned, opencodeProviderUnit, currentProviderHash):
			delete(nextProviders, opencodeProviderUnit)
			out.removed = append(out.removed, opencodeProviderUnit)
		default:
			nextProviders[opencodeProviderUnit] = flow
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
	out.files[name] = targetFile{Data: data, Exists: true}
	return out, nil
}
