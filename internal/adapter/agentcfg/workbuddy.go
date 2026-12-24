package agentcfg

import (
	"slices"
	"strings"

	"flow-router/internal/domain/catalog"
)

var workbuddyModelFields = []string{
	"id", "name", "vendor", "apiKey", "url", "maxInputTokens",
	"maxOutputTokens", "supportsToolCall", "supportsImages", "supportsReasoning", "reasoning",
}

// workbuddyEfforts 是 WorkBuddy 认可的推理档位；supportedEfforts 之外的值会被它静默丢弃。
var workbuddyEfforts = []string{"minimal", "low", "medium", "high", "xhigh", "max"}

type workbuddyDocument struct {
	fields             map[string]any
	models             []map[string]any
	availableModels    []string
	hasAvailableModels bool
}

type workbuddyReasoning struct {
	SupportedEfforts []string `json:"supportedEfforts"`
}

type workbuddyModel struct {
	ID                string              `json:"id"`
	Name              string              `json:"name"`
	Vendor            string              `json:"vendor"`
	APIKey            string              `json:"apiKey"`
	URL               string              `json:"url"`
	MaxInputTokens    int                 `json:"maxInputTokens"`
	MaxOutputTokens   int                 `json:"maxOutputTokens"`
	SupportsToolCall  bool                `json:"supportsToolCall"`
	SupportsImages    bool                `json:"supportsImages"`
	SupportsReasoning bool                `json:"supportsReasoning"`
	Reasoning         *workbuddyReasoning `json:"reasoning,omitempty"`
}

type workbuddyMergeResult struct {
	document         workbuddyDocument
	ownership        logicalOwnership
	added, updated   []string
	removed          []string
	conflicts        []string
	availableChanged bool
}

func emptyWorkbuddyDocument() workbuddyDocument {
	return workbuddyDocument{
		fields:          map[string]any{},
		models:          make([]map[string]any, 0),
		availableModels: make([]string, 0),
	}
}

func parseWorkbuddyDocument(data []byte, exists bool) (workbuddyDocument, error) {
	if !exists {
		return emptyWorkbuddyDocument(), nil
	}
	if len(data) > maxConfigBytes {
		return workbuddyDocument{}, errInvalidConfig
	}
	root, err := decodeJSONRoot(data, maxConfigBytes)
	if err != nil {
		return workbuddyDocument{}, errInvalidConfig
	}
	obj, isObject := root.(map[string]any)
	if !isObject {
		// 现网 models.json 存在根为数组的写法（每项一个模型），等价于 {"models": [...]}；
		// 写入时统一输出 WorkBuddy 读取的对象形态。
		items, isArray := root.([]any)
		if !isArray {
			return workbuddyDocument{}, errInvalidConfig
		}
		obj = map[string]any{"models": items}
	}
	if err := rejectAliasedFields(obj, "models", "availableModels"); err != nil {
		return workbuddyDocument{}, errInvalidConfig
	}
	doc := emptyWorkbuddyDocument()
	doc.fields = obj
	if raw, ok := obj["models"]; ok {
		items, ok := raw.([]any)
		if !ok || len(items) > maxModelEntries {
			return workbuddyDocument{}, errInvalidConfig
		}
		for _, item := range items {
			model, ok := item.(map[string]any)
			if !ok {
				return workbuddyDocument{}, errInvalidConfig
			}
			if err := rejectAliasedFields(model, workbuddyModelFields...); err != nil {
				return workbuddyDocument{}, errInvalidConfig
			}
			id, ok := model["id"].(string)
			if !ok || strings.TrimSpace(id) == "" || hasWorkbuddyModelID(doc.models, id) {
				return workbuddyDocument{}, errInvalidConfig
			}
			doc.models = append(doc.models, model)
		}
	}
	if raw, ok := obj["availableModels"]; ok {
		items, ok := raw.([]any)
		if !ok || len(items) > maxAvailableModels {
			return workbuddyDocument{}, errInvalidConfig
		}
		doc.hasAvailableModels = true
		seen := make(map[string]bool, len(items))
		for _, item := range items {
			id, ok := item.(string)
			if !ok || strings.TrimSpace(id) == "" || seen[id] {
				return workbuddyDocument{}, errInvalidConfig
			}
			seen[id] = true
			doc.availableModels = append(doc.availableModels, id)
		}
	}
	return doc, nil
}

func mapWorkbuddyModels(models []catalog.Model, apiKey, url string) ([]workbuddyModel, error) {
	if len(models) > maxModelEntries {
		return nil, errInvalidConfig
	}
	out := make([]workbuddyModel, 0, len(models))
	seen := make(map[string]bool, len(models))
	for _, model := range models {
		id := model.ModelKey
		if strings.TrimSpace(id) == "" || seen[id] {
			return nil, errInvalidConfig
		}
		seen[id] = true
		out = append(out, workbuddyModel{
			ID: id, Name: model.ModelName, Vendor: "OpenAI", APIKey: apiKey, URL: url,
			MaxInputTokens: model.ContextWindow, MaxOutputTokens: model.MaxOutputTokens,
			SupportsToolCall: model.SupportsToolCall, SupportsImages: model.SupportsVision,
			// WorkBuddy 侧默认开启推理，档位由 reasoning.supportedEfforts 约束，不依赖网关的 supportsReasoning 标记。
			SupportsReasoning: true, Reasoning: workbuddyReasoningFor(model),
		})
	}
	return out, nil
}

func workbuddyReasoningFor(model catalog.Model) *workbuddyReasoning {
	efforts := make([]string, 0)
	if levels, ok := model.ReasoningConfig["levels"].([]any); ok {
		for _, raw := range levels {
			level, ok := raw.(map[string]any)
			if !ok {
				continue
			}
			key, _ := level["key"].(string)
			if slices.Contains(workbuddyEfforts, key) && !slices.Contains(efforts, key) {
				efforts = append(efforts, key)
			}
		}
	}
	if len(efforts) == 0 {
		efforts = []string{"low", "high", "max"}
	}
	return &workbuddyReasoning{SupportedEfforts: efforts}
}

func (m workbuddyModel) fields() map[string]any {
	fields := map[string]any{
		"id": m.ID, "name": m.Name, "vendor": m.Vendor,
		"apiKey": m.APIKey, "url": m.URL,
		"maxInputTokens": m.MaxInputTokens, "maxOutputTokens": m.MaxOutputTokens,
		"supportsToolCall": m.SupportsToolCall,
		"supportsImages":   m.SupportsImages, "supportsReasoning": m.SupportsReasoning,
	}
	if m.Reasoning != nil {
		fields["reasoning"] = *m.Reasoning
	}
	return fields
}

func (d workbuddyDocument) marshal() ([]byte, error) {
	fields := cloneMap(d.fields)
	fields["models"] = d.models
	if d.hasAvailableModels {
		fields["availableModels"] = d.availableModels
	}
	return marshalJSONObject(fields)
}

func mergeWorkbuddy(snap targetSnapshot, origin, apiKey string, models []catalog.Model) (mergeOutput, error) {
	current := snap.files["models.json"]
	doc, err := parseWorkbuddyDocument(current.Data, current.Exists)
	if err != nil {
		return mergeOutput{}, err
	}
	selected, err := mapWorkbuddyModels(models, apiKey, origin+"/v1/chat/completions")
	if err != nil {
		return mergeOutput{}, err
	}
	merged, err := mergeWorkbuddyDocument(doc, snap.owned, selected)
	if err != nil {
		return mergeOutput{}, err
	}
	if !current.Exists && len(models) == 0 && len(merged.added)+len(merged.updated)+len(merged.removed) == 0 {
		return mergeOutput{files: map[string]targetFile{"models.json": {}}, ownership: merged.ownership}, nil
	}
	data, err := merged.document.marshal()
	if err != nil {
		return mergeOutput{}, err
	}
	return mergeOutput{
		files:            map[string]targetFile{"models.json": {Data: data, Exists: true}},
		ownership:        merged.ownership,
		added:            merged.added,
		updated:          merged.updated,
		removed:          merged.removed,
		conflicts:        merged.conflicts,
		availableChanged: merged.availableChanged,
	}, nil
}

func mergeWorkbuddyDocument(doc workbuddyDocument, owned logicalOwnership, selected []workbuddyModel) (workbuddyMergeResult, error) {
	result := workbuddyMergeResult{
		document: workbuddyDocument{
			fields:             cloneMap(doc.fields),
			models:             make([]map[string]any, 0, len(doc.models)+len(selected)),
			availableModels:    cloneAvailableModels(doc),
			hasAvailableModels: doc.hasAvailableModels,
		},
		ownership: logicalOwnership{Units: make(map[string]string)},
		added:     []string{}, updated: []string{}, removed: []string{}, conflicts: []string{},
	}
	selectedByID := make(map[string]workbuddyModel, len(selected))
	for _, model := range selected {
		selectedByID[model.ID] = model
	}

	for _, current := range doc.models {
		id, _ := current["id"].(string)
		model, wanted := selectedByID[id]
		managed := isUnitOwned(owned, id, hashJSON(current))
		switch {
		case wanted && managed:
			updated := applyWorkbuddyFields(current, model)
			if !sameJSON(current, updated) {
				result.updated = append(result.updated, id)
			}
			result.document.models = append(result.document.models, updated)
			result.ownership.Units[id] = hashJSON(updated)
		case wanted:
			result.conflicts = append(result.conflicts, id)
			updated := applyWorkbuddyFields(current, model)
			if !sameJSON(current, updated) {
				result.updated = append(result.updated, id)
			}
			result.document.models = append(result.document.models, updated)
			result.ownership.Units[id] = hashJSON(updated)
		case managed:
			result.removed = append(result.removed, id)
		default:
			result.document.models = append(result.document.models, current)
		}
	}

	for _, model := range selected {
		if hasWorkbuddyModelID(doc.models, model.ID) {
			continue
		}
		entry := model.fields()
		result.document.models = append(result.document.models, entry)
		result.ownership.Units[model.ID] = hashJSON(entry)
		result.added = append(result.added, model.ID)
	}

	if doc.hasAvailableModels && len(doc.availableModels) > 0 {
		result.mergeAvailable(doc.availableModels, owned.Available, selected)
	}
	if len(result.document.models) > maxModelEntries || len(result.document.availableModels) > maxAvailableModels {
		return workbuddyMergeResult{}, errInvalidConfig
	}
	result.document.fields["models"] = result.document.models
	if result.document.hasAvailableModels {
		result.document.fields["availableModels"] = result.document.availableModels
	}
	return result, nil
}

func applyWorkbuddyFields(current map[string]any, model workbuddyModel) map[string]any {
	updated := cloneMap(current)
	for key, value := range model.fields() {
		updated[key] = value
	}
	return updated
}

func (r *workbuddyMergeResult) mergeAvailable(current []string, owned *availableOwnership, selected []workbuddyModel) {
	selectedIDs := make(map[string]bool, len(selected))
	for _, model := range selected {
		selectedIDs[model.ID] = true
	}
	trusted := owned != nil && owned.Hash == hashJSON(current)
	ownedIDs := make(map[string]bool)
	if trusted {
		for _, id := range owned.IDs {
			ownedIDs[id] = true
		}
	}

	next := make([]string, 0, len(current)+len(selected))
	for _, id := range current {
		if ownedIDs[id] && !selectedIDs[id] {
			continue
		}
		next = append(next, id)
	}
	newlyOwned := make([]string, 0)
	for _, model := range selected {
		if containsString(next, model.ID) {
			continue
		}
		next = append(next, model.ID)
		newlyOwned = append(newlyOwned, model.ID)
	}
	r.document.availableModels = next
	r.availableChanged = !sameJSON(current, next)

	if trusted || len(newlyOwned) > 0 {
		ids := make([]string, 0, len(ownedIDs)+len(newlyOwned))
		seen := make(map[string]bool)
		if trusted {
			for _, id := range owned.IDs {
				if selectedIDs[id] && containsString(next, id) && !seen[id] {
					ids = append(ids, id)
					seen[id] = true
				}
			}
		}
		for _, id := range newlyOwned {
			if !seen[id] {
				ids = append(ids, id)
				seen[id] = true
			}
		}
		if len(ids) > 0 {
			r.ownership.Available = &availableOwnership{Hash: hashJSON(next), IDs: ids}
		}
	}
}

func cloneAvailableModels(doc workbuddyDocument) []string {
	if !doc.hasAvailableModels {
		return nil
	}
	return append([]string{}, doc.availableModels...)
}

func hasWorkbuddyModelID(models []map[string]any, id string) bool {
	for _, model := range models {
		if model["id"] == id {
			return true
		}
	}
	return false
}

func containsString(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}
