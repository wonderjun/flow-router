package agentcfg

import (
	"bytes"
	"slices"

	"flow-router/internal/domain/catalog"
)

const (
	zcodeProviderUnit = "flow"
	zcodeProviderName = "Flow Router"
)

func zcodeModelUnit(id string) string { return zcodeProviderUnit + "/" + id }

// zcodeEfforts 是 ZCode reasoningLevel.values 接受的档位。
var zcodeEfforts = []string{"low", "medium", "high", "xhigh", "max"}

type zcodeDocument struct {
	root     map[string]any
	config   map[string]any
	provider map[string]any
	// providerIdx 为 -1 表示尚无 flow provider 规则。
	providerIdx int
	rules       []any
	manualRules []any
}

func zcodeRuleArray(config map[string]any, container, name string) ([]any, bool, error) {
	raw, ok := config[container]
	if !ok {
		return nil, false, nil
	}
	holder, ok := raw.(map[string]any)
	if !ok {
		return nil, false, errInvalidConfig
	}
	rawRules, ok := holder[name]
	if !ok || rawRules == nil {
		return nil, false, nil
	}
	rules, ok := rawRules.([]any)
	if !ok {
		return nil, false, errInvalidConfig
	}
	return rules, true, nil
}

func parseZCodeDocument(data []byte, exists bool) (zcodeDocument, error) {
	doc := zcodeDocument{root: map[string]any{}, config: map[string]any{}, providerIdx: -1}
	if !exists || len(bytes.TrimSpace(data)) == 0 {
		return doc, nil
	}
	rootValue, err := decodeJSONRoot(data, maxConfigBytes)
	if err != nil {
		return zcodeDocument{}, errInvalidConfig
	}
	root, ok := rootValue.(map[string]any)
	if !ok {
		return zcodeDocument{}, errInvalidConfig
	}
	doc.root = root
	rawConfig, ok := root["config"]
	if !ok || rawConfig == nil {
		return doc, nil
	}
	config, ok := rawConfig.(map[string]any)
	if !ok {
		return zcodeDocument{}, errInvalidConfig
	}
	doc.config = config

	rules, _, err := zcodeRuleArray(config, "providerConfigRules", "providerRules")
	if err != nil {
		return zcodeDocument{}, errInvalidConfig
	}
	doc.rules = rules
	doc.manualRules, _, err = zcodeRuleArray(config, "modelConfigRules", "manualProviderModelRules")
	if err != nil {
		return zcodeDocument{}, errInvalidConfig
	}
	for i, raw := range doc.rules {
		rule, ok := raw.(map[string]any)
		if !ok {
			return zcodeDocument{}, errInvalidConfig
		}
		if rule["providerId"] == zcodeProviderUnit {
			if doc.providerIdx >= 0 {
				return zcodeDocument{}, errInvalidConfig
			}
			doc.providerIdx, doc.provider = i, rule
		}
	}
	return doc, nil
}

func zcodeProviderBody(rule map[string]any) map[string]any {
	body := cloneMap(rule)
	if cfg, ok := body["config"].(map[string]any); ok {
		cfg = cloneMap(cfg)
		delete(cfg, "personalModelIds")
		delete(cfg, "modelOrder")
		body["config"] = cfg
	}
	return body
}

func zcodeProviderModelIDs(rule map[string]any) []string {
	cfg, _ := rule["config"].(map[string]any)
	raw, _ := cfg["personalModelIds"].([]any)
	out := make([]string, 0, len(raw))
	for _, item := range raw {
		if id, ok := item.(string); ok {
			out = append(out, id)
		}
	}
	return out
}

func zcodeManualHas(doc zcodeDocument, id string) bool {
	for _, raw := range doc.manualRules {
		rule, _ := raw.(map[string]any)
		if rule["providerId"] == zcodeProviderUnit && rule["modelId"] == id {
			return true
		}
	}
	return false
}

func zcodeModelRule(model catalog.Model) map[string]any {
	properties := map[string]any{
		"contextWindow": model.ContextWindow,
		"inputFormat":   map[string]any{"supportsImage": model.SupportsVision},
	}
	optionSpecs := map[string]any{"maxOutputTokens": map[string]any{"max": model.MaxOutputTokens}}
	if model.SupportsReasoning {
		optionSpecs["reasoningLevel"] = map[string]any{"values": stringSlice(reasoningEfforts(model, zcodeEfforts))}
	}
	return map[string]any{
		"providerId": zcodeProviderUnit, "modelId": model.ModelKey,
		"config": map[string]any{"properties": properties, "optionSpecs": optionSpecs},
	}
}

func zcodeApplyModelRule(entry, desired map[string]any) map[string]any {
	updated := cloneMap(entry)
	updated["providerId"], updated["modelId"] = desired["providerId"], desired["modelId"]
	cfg, _ := updated["config"].(map[string]any)
	if cfg == nil {
		cfg = map[string]any{}
	}
	cfg = cloneMap(cfg)
	want := desired["config"].(map[string]any)
	for _, section := range []string{"properties", "optionSpecs"} {
		current, _ := cfg[section].(map[string]any)
		if current == nil {
			current = map[string]any{}
		}
		current = cloneMap(current)
		for key, value := range want[section].(map[string]any) {
			current[key] = value
		}
		cfg[section] = current
	}
	if _, ok := want["optionSpecs"].(map[string]any)["reasoningLevel"]; !ok {
		delete(cfg["optionSpecs"].(map[string]any), "reasoningLevel")
	}
	updated["config"] = cfg
	return updated
}

func zcodeModelRuleEntry(rule map[string]any) (string, map[string]any, bool) {
	id, ok := rule["modelId"].(string)
	if !ok || id == "" {
		return "", nil, false
	}
	return id, rule, true
}

func mergeZCode(snap targetSnapshot, origin, apiKey string, models []catalog.Model) (mergeOutput, error) {
	current := snap.files["provider_config.json"]
	doc, err := parseZCodeDocument(current.Data, current.Exists)
	if err != nil {
		return mergeOutput{}, err
	}
	out := mergeOutput{files: map[string]targetFile{"provider_config.json": {}}, ownership: emptyOwnership()}

	root := cloneMap(doc.root)
	config := cloneMap(doc.config)
	if _, ok := root["schemaVersion"]; !ok {
		root["schemaVersion"] = 1
	}
	root["config"] = config

	nextRules := make([]any, 0, len(doc.rules)+1)
	for _, raw := range doc.rules {
		nextRules = append(nextRules, raw)
	}
	provider := cloneMap(doc.provider)
	hasProvider := doc.providerIdx >= 0
	currentProviderHash := ""
	if hasProvider {
		currentProviderHash = hashJSON(zcodeProviderBody(doc.provider))
	}

	modelRules, hasModelRules, err := zcodeRuleArray(config, "modelConfigRules", "providerModelRules")
	if err != nil {
		return mergeOutput{}, err
	}
	currentModelRules := make([]map[string]any, 0, len(modelRules))
	for _, raw := range modelRules {
		rule, ok := raw.(map[string]any)
		if !ok {
			return mergeOutput{}, errInvalidConfig
		}
		currentModelRules = append(currentModelRules, rule)
	}

	selected := make(map[string]catalog.Model, len(models))
	for _, model := range models {
		selected[model.ModelKey] = model
	}
	var modelAdded, modelUpdated, modelRemoved, modelConflicts []string
	removedIDs := make(map[string]bool)
	nextModelRules := make([]any, 0, len(currentModelRules)+len(models))
	for _, rule := range currentModelRules {
		id, entry, ok := zcodeModelRuleEntry(rule)
		if entry["providerId"] != zcodeProviderUnit || !ok {
			nextModelRules = append(nextModelRules, rule)
			continue
		}
		unit := zcodeModelUnit(id)
		currentHash := hashJSON(entry)
		model, wanted := selected[id]
		if !wanted {
			if isUnitOwned(snap.owned, unit, currentHash) {
				modelRemoved = append(modelRemoved, unit)
				removedIDs[id] = true
			} else {
				nextModelRules = append(nextModelRules, entry)
			}
			continue
		}
		updated := zcodeApplyModelRule(entry, zcodeModelRule(model))
		nextHash := hashJSON(updated)
		if nextHash != currentHash {
			if !isUnitOwned(snap.owned, unit, currentHash) {
				modelConflicts = append(modelConflicts, unit)
			}
			modelUpdated = append(modelUpdated, unit)
		}
		nextModelRules = append(nextModelRules, updated)
		out.ownership.Units[unit] = nextHash
	}
	ids := make([]string, 0, len(doc.provider)+len(models))
	for _, id := range zcodeProviderModelIDs(doc.provider) {
		if !removedIDs[id] {
			ids = append(ids, id)
		}
	}
	for _, model := range models {
		id := model.ModelKey
		if slices.Contains(ids, id) {
			continue
		}
		ids = append(ids, id)
		if zcodeManualHas(doc, id) {
			continue
		}
		entry := zcodeModelRule(model)
		unit := zcodeModelUnit(id)
		nextModelRules = append(nextModelRules, entry)
		out.ownership.Units[unit] = hashJSON(entry)
		modelAdded = append(modelAdded, unit)
	}

	if len(models) > 0 {
		cfg, _ := provider["config"].(map[string]any)
		if cfg == nil {
			cfg = map[string]any{}
		}
		cfg = cloneMap(cfg)
		cfg["group"] = "standard-personal"
		cfg["access"] = map[string]any{"type": "api-key", "apiKey": apiKey}
		cfg["api"] = map[string]any{"type": "openai-chat-completions", "baseUrl": origin + "/v1"}
		cfg["personalModelIds"] = stringSlice(ids)
		cfg["modelOrder"] = stringSlice(ids)
		provider["providerId"], provider["providerName"], provider["enabled"] = zcodeProviderUnit, zcodeProviderName, true
		provider["config"] = cfg
		nextProviderHash := hashJSON(zcodeProviderBody(provider))
		switch {
		case !hasProvider:
			out.added = append(out.added, zcodeProviderUnit)
			nextRules = append(nextRules, provider)
		case nextProviderHash == currentProviderHash:
			nextRules[doc.providerIdx] = provider
		default:
			if !isUnitOwned(snap.owned, zcodeProviderUnit, currentProviderHash) {
				out.conflicts = append(out.conflicts, zcodeProviderUnit)
			}
			out.updated = append(out.updated, zcodeProviderUnit)
			nextRules[doc.providerIdx] = provider
		}
		out.ownership.Units[zcodeProviderUnit] = nextProviderHash
	} else if hasProvider {
		// 托管模型的 id 已在上方移出 ids，这里剩下的都是未托管模型。
		remaining := slices.Clone(ids)
		// 不在 personalModelIds 里的未托管 flow 规则同样属于用户配置，不能让 provider 被删后变成孤儿。
		orphanUnmanaged := false
		for _, rule := range currentModelRules {
			if rid, entry, ok := zcodeModelRuleEntry(rule); ok && entry["providerId"] == zcodeProviderUnit && !slices.Contains(ids, rid) &&
				!isUnitOwned(snap.owned, zcodeModelUnit(rid), hashJSON(entry)) {
				orphanUnmanaged = true
			}
		}
		switch {
		case len(remaining) > 0 || orphanUnmanaged:
			cfg, _ := provider["config"].(map[string]any)
			if cfg != nil {
				cfg = cloneMap(cfg)
				cfg["personalModelIds"], cfg["modelOrder"] = stringSlice(remaining), stringSlice(remaining)
				provider["config"] = cfg
			}
			nextRules[doc.providerIdx] = provider
		case isUnitOwned(snap.owned, zcodeProviderUnit, currentProviderHash):
			nextRules = slices.Delete(nextRules, doc.providerIdx, doc.providerIdx+1)
			out.removed = append(out.removed, zcodeProviderUnit)
		default:
			nextRules[doc.providerIdx] = provider
		}
	}
	out.added = append(out.added, modelAdded...)
	out.updated = append(out.updated, modelUpdated...)
	out.removed = append(out.removed, modelRemoved...)
	out.conflicts = append(out.conflicts, modelConflicts...)

	if hasProvider || len(nextRules) > 0 || len(models) > 0 {
		pcr, _ := config["providerConfigRules"].(map[string]any)
		if pcr == nil {
			pcr = map[string]any{}
		}
		pcr = cloneMap(pcr)
		pcr["providerRules"] = nextRules
		config["providerConfigRules"] = pcr
	}
	if hasModelRules || len(nextModelRules) > 0 || len(models) > 0 {
		mcr, _ := config["modelConfigRules"].(map[string]any)
		if mcr == nil {
			mcr = map[string]any{}
		}
		mcr = cloneMap(mcr)
		mcr["providerModelRules"] = nextModelRules
		if _, ok := mcr["manualProviderModelRules"]; !ok {
			mcr["manualProviderModelRules"] = []any{}
		}
		config["modelConfigRules"] = mcr
	}
	if !current.Exists && len(models) == 0 && len(out.added)+len(out.updated)+len(out.removed) == 0 {
		return out, nil
	}
	data, err := marshalJSONObject(root)
	if err != nil {
		return mergeOutput{}, err
	}
	out.files["provider_config.json"] = targetFile{Data: data, Exists: true}
	return out, nil
}
