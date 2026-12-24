package agentcfg

import (
	"bytes"
	"encoding/json"
	"maps"
	"slices"
	"strings"

	"flow-router/internal/ports"
)

const absentConfigHash = "absent"

type logicalOwnership struct {
	Units     map[string]string
	Available *availableOwnership
}

type availableOwnership struct {
	Hash string   `json:"hash"`
	IDs  []string `json:"ids"`
}

type storedOwnership struct {
	Version   int                 `json:"version"`
	Units     map[string]string   `json:"units"`
	Available *availableOwnership `json:"availableModels,omitempty"`
	Pending   *pendingOwnership   `json:"pending,omitempty"`
}

type pendingOwnership struct {
	TargetBefore    string              `json:"targetBefore"`
	TargetAfter     string              `json:"targetAfter"`
	UnitsBefore     map[string]string   `json:"unitsBefore"`
	AvailableBefore *availableOwnership `json:"availableModelsBefore,omitempty"`
}

func emptyOwnership() logicalOwnership {
	return logicalOwnership{Units: make(map[string]string)}
}

func parseOwnership(data []byte) (storedOwnership, error) {
	if len(data) > maxStateBytes {
		return storedOwnership{}, errInvalidState
	}
	obj, err := decodeJSONObject(data, maxStateBytes)
	if err != nil {
		return storedOwnership{}, errInvalidState
	}
	if err := rejectAliasedFields(obj, "version", "units", "availableModels", "pending"); err != nil {
		return storedOwnership{}, errInvalidState
	}
	if err := rejectNestedStateAliases(obj); err != nil {
		return storedOwnership{}, errInvalidState
	}
	encoded, err := json.Marshal(obj)
	if err != nil {
		return storedOwnership{}, errInvalidState
	}
	var stored storedOwnership
	if err := json.Unmarshal(encoded, &stored); err != nil || stored.Version != 1 || stored.Units == nil {
		return storedOwnership{}, errInvalidState
	}
	if err := validateUnitOwnership(stored.Units); err != nil {
		return storedOwnership{}, err
	}
	if err := validateAvailableOwnership(stored.Available); err != nil {
		return storedOwnership{}, err
	}
	if stored.Pending != nil {
		if !validContentHash(stored.Pending.TargetBefore) || !validContentHash(stored.Pending.TargetAfter) {
			return storedOwnership{}, errInvalidState
		}
		if stored.Pending.UnitsBefore == nil {
			return storedOwnership{}, errInvalidState
		}
		if err := validateUnitOwnership(stored.Pending.UnitsBefore); err != nil {
			return storedOwnership{}, err
		}
		if err := validateAvailableOwnership(stored.Pending.AvailableBefore); err != nil {
			return storedOwnership{}, err
		}
	}
	return stored, nil
}

func rejectNestedStateAliases(obj map[string]any) error {
	if raw, ok := obj["availableModels"]; ok && raw != nil {
		available, ok := raw.(map[string]any)
		if !ok {
			return errInvalidState
		}
		if err := rejectAliasedFields(available, "hash", "ids"); err != nil {
			return errInvalidState
		}
	}
	raw, ok := obj["pending"]
	if !ok || raw == nil {
		return nil
	}
	pending, ok := raw.(map[string]any)
	if !ok {
		return errInvalidState
	}
	if err := rejectAliasedFields(pending, "targetBefore", "targetAfter", "unitsBefore", "availableModelsBefore"); err != nil {
		return errInvalidState
	}
	if raw, ok := pending["availableModelsBefore"]; ok && raw != nil {
		available, ok := raw.(map[string]any)
		if !ok {
			return errInvalidState
		}
		if err := rejectAliasedFields(available, "hash", "ids"); err != nil {
			return errInvalidState
		}
	}
	return nil
}

func marshalOwnership(owned logicalOwnership, pending *pendingOwnership) ([]byte, error) {
	stored := storedOwnership{
		Version:   1,
		Units:     cloneStringMap(owned.Units),
		Available: cloneAvailableOwnership(owned.Available),
		Pending:   pending,
	}
	data, err := json.MarshalIndent(stored, "", "  ")
	if err != nil {
		return nil, errInvalidState
	}
	data = append(data, '\n')
	if len(data) > maxStateBytes {
		return nil, errInvalidState
	}
	return data, nil
}

func resolveOwnership(stored storedOwnership, targetHash string) (logicalOwnership, error) {
	if stored.Pending == nil {
		return logicalOwnership{Units: stored.Units, Available: stored.Available}, nil
	}
	switch targetHash {
	case stored.Pending.TargetBefore:
		return logicalOwnership{
			Units:     stored.Pending.UnitsBefore,
			Available: stored.Pending.AvailableBefore,
		}, nil
	case stored.Pending.TargetAfter:
		return logicalOwnership{Units: stored.Units, Available: stored.Available}, nil
	default:
		return logicalOwnership{}, errStateMismatch
	}
}

func validateUnitOwnership(units map[string]string) error {
	if len(units) > maxModelEntries {
		return errInvalidState
	}
	for id, hash := range units {
		if strings.TrimSpace(id) == "" || !validContentHash(hash) {
			return errInvalidState
		}
	}
	return nil
}

func validateAvailableOwnership(owned *availableOwnership) error {
	if owned == nil {
		return nil
	}
	if !validContentHash(owned.Hash) || len(owned.IDs) > maxModelEntries {
		return errInvalidState
	}
	seen := make(map[string]bool, len(owned.IDs))
	for _, id := range owned.IDs {
		if strings.TrimSpace(id) == "" || seen[id] {
			return errInvalidState
		}
		seen[id] = true
	}
	return nil
}

func validContentHash(hash string) bool {
	const prefix = "sha256:"
	if !strings.HasPrefix(hash, prefix) || len(hash) != len(prefix)+64 {
		return false
	}
	for _, r := range strings.TrimPrefix(hash, prefix) {
		if (r < '0' || r > '9') && (r < 'a' || r > 'f') {
			return false
		}
	}
	return true
}

func cloneStringMap(src map[string]string) map[string]string {
	out := make(map[string]string, len(src))
	for key, value := range src {
		out[key] = value
	}
	return out
}

func cloneAvailableOwnership(src *availableOwnership) *availableOwnership {
	if src == nil {
		return nil
	}
	return &availableOwnership{Hash: src.Hash, IDs: append([]string(nil), src.IDs...)}
}

func isUnitOwned(owned logicalOwnership, unit, hash string) bool {
	return owned.Units[unit] != "" && owned.Units[unit] == hash
}

func fingerprintFiles(files map[string]targetFile, names []string) string {
	type entry struct {
		Name   string `json:"name"`
		Exists bool   `json:"exists"`
		Hash   string `json:"hash"`
	}
	list := make([]entry, 0, len(names))
	for _, name := range names {
		f := files[name]
		list = append(list, entry{Name: name, Exists: f.Exists, Hash: configFingerprint(f.Data, f.Exists)})
	}
	data, err := json.Marshal(list)
	if err != nil {
		panic("agentcfg: fingerprint marshal failed")
	}
	return hashBytes(data)
}

type revisionModel struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Context int    `json:"context"`
	MaxOut  int    `json:"maxOut"`
	Tool    bool   `json:"tool"`
	Vision  bool   `json:"vision"`
	Reason  bool   `json:"reason"`
}

func previewRevision(origin, path string, request ports.AgentSyncRequest, snap targetSnapshot) string {
	models := make([]revisionModel, 0, len(request.Models))
	for _, m := range request.Models {
		models = append(models, revisionModel{
			ID: m.ModelKey, Name: m.ModelName, Context: m.ContextWindow, MaxOut: m.MaxOutputTokens,
			Tool: m.SupportsToolCall, Vision: m.SupportsVision, Reason: m.SupportsReasoning,
		})
	}
	input := struct {
		Version    int                 `json:"version"`
		Origin     string              `json:"origin"`
		Path       string              `json:"path"`
		Location   ports.AgentLocation `json:"location"`
		KeyID      string              `json:"keyId"`
		SecretHash string              `json:"secretHash"`
		Models     []revisionModel     `json:"models"`
		Target     string              `json:"target"`
		State      string              `json:"state"`
	}{
		Version: 1, Origin: origin, Path: path, Location: request.Location, KeyID: request.KeyID,
		SecretHash: hashString(request.APIKey), Models: models,
		Target: snap.targetHash, State: configFingerprint(snap.stateBytes, snap.stateExists),
	}
	data, err := json.Marshal(input)
	if err != nil {
		panic("agentcfg: revision marshal failed")
	}
	return hashBytes(data)
}

func sameTargetFiles(spec targetSpec, a, b map[string]targetFile) bool {
	for _, name := range spec.fileNames {
		if a[name].Exists != b[name].Exists {
			return false
		}
		if a[name].Exists && !bytes.Equal(a[name].Data, b[name].Data) {
			return false
		}
	}
	return true
}

func sameOwnership(a, b logicalOwnership) bool {
	if !maps.Equal(a.Units, b.Units) {
		return false
	}
	if (a.Available == nil) != (b.Available == nil) {
		return false
	}
	return a.Available == nil || (a.Available.Hash == b.Available.Hash && slices.Equal(a.Available.IDs, b.Available.IDs))
}
