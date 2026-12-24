package agentcfg

import (
	"strings"

	"flow-router/internal/domain/catalog"
)

const (
	codexModelUnit    = "model"
	codexProviderUnit = "model_provider"
	codexTableUnit    = "model_providers.flow"
	codexAuthUnit     = "OPENAI_API_KEY"
)

type unitDiff struct {
	unit     string
	diffKind string
	conflict bool
}

func mergeCodex(snap targetSnapshot, origin, apiKey string, models []catalog.Model) (mergeOutput, error) {
	curCfg := snap.files["config.toml"]
	cfgSrc := string(curCfg.Data)
	lines := splitLinesKeepEnds(cfgSrc)
	layout, err := scanTomlLayout(lines)
	if err != nil {
		return mergeOutput{}, err
	}

	out := mergeOutput{
		files:     make(map[string]targetFile, 2),
		ownership: emptyOwnership(),
	}
	diffs := make([]unitDiff, 0, 4)
	hasModels := len(models) > 0

	desiredModelBody, desiredModelVal := "", ""
	if hasModels {
		desiredModelVal = models[0].ModelKey
		desiredModelBody = "model = " + formatTOMLString(desiredModelVal)
	}
	modelEdit, modelHash, d, err := rootTOMLEdit(lines, layout.modelIdx, codexModelUnit, desiredModelBody, desiredModelVal, hasModels, snap.owned)
	if err != nil {
		return mergeOutput{}, err
	}
	diffs = append(diffs, d...)
	if modelHash != "" {
		out.ownership.Units[codexModelUnit] = modelHash
	}

	desiredProviderBody := "model_provider = " + formatTOMLString("flow")
	providerEdit, providerHash, d, err := rootTOMLEdit(lines, layout.providerIdx, codexProviderUnit, desiredProviderBody, "flow", hasModels, snap.owned)
	if err != nil {
		return mergeOutput{}, err
	}
	diffs = append(diffs, d...)
	if providerHash != "" {
		out.ownership.Units[codexProviderUnit] = providerHash
	}

	tableEdit, tableHash, d := flowTableEdit(lines, layout, origin, hasModels, snap.owned)
	diffs = append(diffs, d...)
	if tableHash != "" {
		out.ownership.Units[codexTableUnit] = tableHash
	}

	nextCfgSrc := applyTOMLEdits(lines, layout, modelEdit, providerEdit, origin, tableEdit, preferredEOL(cfgSrc))
	out.files["config.toml"] = targetFile{Data: []byte(nextCfgSrc), Exists: curCfg.Exists || nextCfgSrc != ""}

	authOut, authHash, d, err := mergeCodexAuth(snap.files["auth.json"], apiKey, hasModels, snap.owned)
	if err != nil {
		return mergeOutput{}, err
	}
	diffs = append(diffs, d...)
	out.files["auth.json"] = authOut
	if authHash != "" {
		out.ownership.Units[codexAuthUnit] = authHash
	}

	for _, item := range diffs {
		switch item.diffKind {
		case "added":
			out.added = append(out.added, item.unit)
		case "updated":
			out.updated = append(out.updated, item.unit)
		case "removed":
			out.removed = append(out.removed, item.unit)
		}
		if item.conflict {
			out.conflicts = append(out.conflicts, item.unit)
		}
	}
	return out, nil
}

func rootTOMLEdit(lines []string, idx int, unit, desiredBody, desiredVal string, hasModels bool, owned logicalOwnership) (tomlEdit, string, []unitDiff, error) {
	if idx < 0 {
		if !hasModels {
			return tomlEdit{mode: tomlKeep}, "", nil, nil
		}
		return tomlEdit{mode: tomlSet, body: desiredBody}, hashString(desiredBody), []unitDiff{{unit: unit, diffKind: "added"}}, nil
	}
	curVal, ok := tomlStringValueFromLine(lines[idx])
	if !ok {
		return tomlEdit{}, "", nil, errUnsupportedTomlValue
	}
	curBody := lineBody(lines[idx])
	curHash := hashString(curBody)
	managed := isUnitOwned(owned, unit, curHash)
	if !hasModels {
		if managed {
			return tomlEdit{mode: tomlRemove}, "", []unitDiff{{unit: unit, diffKind: "removed"}}, nil
		}
		return tomlEdit{mode: tomlKeep}, "", nil, nil
	}
	if curVal == desiredVal {
		return tomlEdit{mode: tomlKeep}, curHash, nil, nil
	}
	newBody := desiredBody + inlineCommentSuffix(lines[idx])
	return tomlEdit{mode: tomlSet, body: newBody}, hashString(newBody), []unitDiff{{unit: unit, diffKind: "updated", conflict: !managed}}, nil
}

func flowTableEdit(lines []string, layout tomlLayout, origin string, hasModels bool, owned logicalOwnership) (tomlEdit, string, []unitDiff) {
	desiredBodies := flowTableBodies(origin)
	desiredHash := hashString(strings.Join(desiredBodies, "\n"))
	if !layout.flowFound {
		if !hasModels {
			return tomlEdit{mode: tomlKeep}, "", nil
		}
		return tomlEdit{mode: tomlSet}, desiredHash, []unitDiff{{unit: codexTableUnit, diffKind: "added"}}
	}
	block := lines[layout.flowStart:layout.flowEnd]
	curBodies := make([]string, 0, len(block))
	for _, line := range block {
		curBodies = append(curBodies, lineBody(line))
	}
	curHash := hashString(strings.Join(curBodies, "\n"))
	managed := isUnitOwned(owned, codexTableUnit, curHash)
	if !hasModels {
		if managed {
			return tomlEdit{mode: tomlRemove}, "", []unitDiff{{unit: codexTableUnit, diffKind: "removed"}}
		}
		return tomlEdit{mode: tomlKeep}, "", nil
	}
	if strings.Join(curBodies, "\n") == strings.Join(desiredBodies, "\n") {
		return tomlEdit{mode: tomlKeep}, curHash, nil
	}
	return tomlEdit{mode: tomlSet}, desiredHash, []unitDiff{{unit: codexTableUnit, diffKind: "updated", conflict: !managed}}
}

func mergeCodexAuth(current targetFile, apiKey string, hasModels bool, owned logicalOwnership) (targetFile, string, []unitDiff, error) {
	obj := map[string]any{}
	if current.Exists {
		parsed, err := decodeJSONObject(current.Data, maxConfigBytes)
		if err != nil {
			return targetFile{}, "", nil, errInvalidConfig
		}
		if err := rejectAliasedFields(parsed, "OPENAI_API_KEY"); err != nil {
			return targetFile{}, "", nil, errInvalidConfig
		}
		obj = parsed
	}
	if !hasModels {
		if prev, ok := owned.Units[codexAuthUnit]; ok {
			if raw, exists := obj["OPENAI_API_KEY"].(string); exists && raw != "" && hashString(raw) == prev {
				return current, prev, nil, nil
			}
		}
		return current, "", nil, nil
	}
	var curSecret string
	present := false
	if raw, ok := obj["OPENAI_API_KEY"]; ok && raw != nil {
		value, ok := raw.(string)
		if !ok {
			return targetFile{}, "", nil, errInvalidConfig
		}
		curSecret, present = value, true
	}
	if !present || curSecret == "" {
		obj["OPENAI_API_KEY"] = apiKey
		data, err := marshalJSONObject(obj)
		if err != nil {
			return targetFile{}, "", nil, err
		}
		kind := "added"
		if present {
			kind = "updated"
		}
		return targetFile{Data: data, Exists: true}, hashString(apiKey), []unitDiff{{unit: codexAuthUnit, diffKind: kind}}, nil
	}
	if curSecret == apiKey {
		return current, hashString(curSecret), nil, nil
	}
	managed := isUnitOwned(owned, codexAuthUnit, hashString(curSecret))
	obj["OPENAI_API_KEY"] = apiKey
	data, err := marshalJSONObject(obj)
	if err != nil {
		return targetFile{}, "", nil, err
	}
	return targetFile{Data: data, Exists: true}, hashString(apiKey), []unitDiff{{unit: codexAuthUnit, diffKind: "updated", conflict: !managed}}, nil
}
