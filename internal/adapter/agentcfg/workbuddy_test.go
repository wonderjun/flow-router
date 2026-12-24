package agentcfg

import (
	"context"
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"flow-router/internal/ports"
)

func TestWorkbuddyConflictPreservesUnknownFieldsAndFilter(t *testing.T) {
	target, home, stateDir := newTestTarget(t)
	fixture := `{
  "theme": "dark",
  "models": [
    {"id":"keep","name":"Keep","vendor":"Other","apiKey":"user-key","x-extra":{"nested":true}},
    {"id":"same","name":"SameUser","vendor":"Other","apiKey":"other-key","custom":7}
  ],
  "availableModels":["keep","same"]
}`
	path := filepath.Join(home, ".workbuddy", "models.json")
	mustWriteFile(t, path, fixture)
	req := requestForTest(ports.AgentWorkbuddy, "key-1", "same", "new")

	preview, err := target.Plan(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(preview.Conflicts, []string{"same"}) || !slices.Equal(preview.Added, []string{"new"}) || !slices.Equal(preview.Updated, []string{"same"}) || !preview.AvailableModelsChanged {
		t.Fatalf("unexpected workbuddy preview: %+v", preview)
	}
	if _, err := target.Apply(context.Background(), req, preview.Revision, false); err == nil {
		t.Fatal("workbuddy conflict applied without allowOverwrite")
	}
	if string(mustReadFile(t, path)) != fixture {
		t.Fatal("rejected workbuddy apply modified file")
	}
	if pathExists(path+".bak") || pathExists(stateFilePath(stateDir, ports.AgentWorkbuddy)) {
		t.Fatal("rejected workbuddy apply created backup or state")
	}

	_, res := applyOK(t, target, req, true)
	if res.BackupPath == "" || string(mustReadFile(t, res.BackupPath)) != fixture {
		t.Fatal("workbuddy backup mismatch")
	}
	doc, err := parseWorkbuddyDocument(mustReadFile(t, path), true)
	if err != nil || len(doc.models) != 3 {
		t.Fatal("merged workbuddy models count wrong")
	}
	if doc.fields["theme"] != "dark" || !slices.Equal(doc.availableModels, []string{"keep", "same", "new"}) {
		t.Fatal("workbuddy top field or availableModels wrong")
	}
	if doc.models[0]["x-extra"] == nil || !sameJSON(doc.models[0]["x-extra"], map[string]any{"nested": true}) {
		t.Fatal("unmanaged user model was modified")
	}
	same := doc.models[1]
	if same["vendor"] != "OpenAI" || same["url"] != testOrigin+"/v1/chat/completions" || same["apiKey"] != testSecret || same["custom"].(json.Number).String() != "7" {
		t.Fatal("conflict model not merged as expected")
	}
	stored, err := parseOwnership(mustReadFile(t, stateFilePath(stateDir, ports.AgentWorkbuddy)))
	if err != nil || stored.Available == nil || !slices.Equal(stored.Available.IDs, []string{"new"}) {
		t.Fatal("expected only newly appended availableModels id in ownership state")
	}
}

func TestWorkbuddyAvailableModelsSemanticsAndLifecycle(t *testing.T) {
	for _, tc := range []struct {
		name, fixture string
		wantFirst     []string
		hasFilter     bool
	}{
		{"absent", `{"models":[]}`, nil, false},
		{"empty", `{"models":[],"availableModels":[]}`, []string{}, true},
		{"non-empty", `{"models":[{"id":"user-m","name":"User M"}],"availableModels":["keep"]}`, []string{"keep", "a", "b"}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			target, home, _ := newTestTarget(t)
			path := filepath.Join(home, ".workbuddy", "models.json")
			mustWriteFile(t, path, tc.fixture)
			applyOK(t, target, requestForTest(ports.AgentWorkbuddy, "key-1", "a", "b"), false)
			doc, err := parseWorkbuddyDocument(mustReadFile(t, path), true)
			if err != nil || doc.hasAvailableModels != tc.hasFilter || !slices.Equal(doc.availableModels, tc.wantFirst) {
				t.Fatalf("first availableModels = %v has=%v", doc.availableModels, doc.hasAvailableModels)
			}
			if tc.name != "non-empty" {
				return
			}
			applyOK(t, target, requestForTest(ports.AgentWorkbuddy, "key-1", "b"), false)
			doc, _ = parseWorkbuddyDocument(mustReadFile(t, path), true)
			if !slices.Equal(doc.availableModels, []string{"keep", "b"}) {
				t.Fatalf("owned unselected ID not removed from filter: %v", doc.availableModels)
			}
			applyOK(t, target, requestForTest(ports.AgentWorkbuddy, "key-1"), false)
			doc, _ = parseWorkbuddyDocument(mustReadFile(t, path), true)
			if !slices.Equal(doc.availableModels, []string{"keep"}) || len(doc.models) != 1 || doc.models[0]["id"] != "user-m" {
				t.Fatalf("user model/filter removed on clear: models=%d", len(doc.models))
			}
		})
	}
}

func TestWorkbuddyExternalEditConservativeOwnership(t *testing.T) {
	target, home, _ := newTestTarget(t)
	_, res := applyOK(t, target, requestForTest(ports.AgentWorkbuddy, "key-1", "a", "b"), false)
	doc, err := parseWorkbuddyDocument(mustReadFile(t, res.Path), true)
	if err != nil {
		t.Fatal(err)
	}
	doc.models[1]["name"] = "Human Renamed B"
	doc.fields["humanTop"] = true
	data, err := doc.marshal()
	if err != nil {
		t.Fatal(err)
	}
	mustWriteFile(t, res.Path, string(data))

	keepA := requestForTest(ports.AgentWorkbuddy, "key-1", "a")
	preview, err := target.Plan(context.Background(), keepA)
	if err != nil || len(preview.Removed) != 0 || len(preview.Conflicts) != 0 {
		t.Fatalf("unexpected preview while keeping a: %+v %v", preview, err)
	}
	applyOK(t, target, keepA, false)

	preview, err = target.Plan(context.Background(), requestForTest(ports.AgentWorkbuddy, "key-1"))
	if err != nil || !slices.Equal(preview.Removed, []string{"a"}) || len(preview.Conflicts) != 0 {
		t.Fatalf("external edit lost ownership protection: %+v %v", preview, err)
	}
	applyOK(t, target, requestForTest(ports.AgentWorkbuddy, "key-1"), false)
	got, _ := parseWorkbuddyDocument(mustReadFile(t, filepath.Join(home, ".workbuddy", "models.json")), true)
	if len(got.models) != 1 || got.models[0]["id"] != "b" || got.models[0]["name"] != "Human Renamed B" || got.fields["humanTop"] != true {
		t.Fatal("human-edited model or top field not preserved")
	}

	pB, err := target.Plan(context.Background(), requestForTest(ports.AgentWorkbuddy, "key-1", "b"))
	if err != nil || !slices.Contains(pB.Conflicts, "b") || strings.Contains(strings.Join(pB.Conflicts, ","), testSecret) {
		t.Fatalf("externally edited b did not conflict on reselect: %+v %v", pB, err)
	}
}

func TestWorkbuddyRootArrayDocumentAccepted(t *testing.T) {
	target, home, _ := newTestTarget(t)
	path := filepath.Join(home, ".workbuddy", "models.json")
	mustWriteFile(t, path, "[]")

	req := requestForTest(ports.AgentWorkbuddy, "key-1", "a", "b")
	preview, err := target.Plan(context.Background(), req)
	if err != nil || !slices.Equal(preview.Added, []string{"a", "b"}) {
		t.Fatalf("empty root array rejected or not planned: %+v %v", preview, err)
	}
	doc, err := parseWorkbuddyDocument([]byte(preview.Files[0].Content), true)
	if err != nil || len(doc.fields) != 1 || len(doc.models) != 2 || doc.hasAvailableModels {
		t.Fatalf("root array not normalized to object form: %+v %v", doc, err)
	}
	if !sameJSON(doc.models[0]["reasoning"], map[string]any{"supportedEfforts": []string{"low", "high", "max"}}) {
		t.Fatalf("reasoning levels fallback wrong: %v", doc.models[0]["reasoning"])
	}
	if _, res := applyOK(t, target, req, false); string(mustReadFile(t, res.BackupPath)) != "[]" {
		t.Fatal("root array backup mismatch")
	}
	assertPreviewFilesMatchWritten(t, preview, []string{path})
}

func TestWorkbuddyRootArrayKeepsUnmanagedModelsAndMapsReasoning(t *testing.T) {
	target, home, _ := newTestTarget(t)
	path := filepath.Join(home, ".workbuddy", "models.json")
	user := `{"id":"deepseek-flash","name":"DeepSeek-V4.1-Flash","vendor":"DeepSeek","url":"https://api.deepseek.com/chat/completions","apiKey":"user-key","supportsToolCall":true,"supportsImages":true,"supportsReasoning":true,"reasoning":{"defaultEffort":"high","supportedEfforts":["high","max"]},"maxInputTokens":"128000","maxOutputTokens":384000}`
	mustWriteFile(t, path, "[\n  "+user+"\n]")
	wantUser, err := decodeJSONRoot([]byte(user), maxConfigBytes)
	if err != nil {
		t.Fatal(err)
	}

	req := requestForTest(ports.AgentWorkbuddy, "key-1", "new")
	req.Models[0].ReasoningConfig = map[string]any{"levels": []any{
		map[string]any{"key": "max"}, map[string]any{"key": "bogus"}, map[string]any{"key": "high"}, map[string]any{"key": "xhigh"},
	}}
	preview, err := target.Plan(context.Background(), req)
	if err != nil || !slices.Equal(preview.Added, []string{"new"}) || len(preview.Conflicts) != 0 {
		t.Fatalf("unexpected root array preview: %+v %v", preview, err)
	}
	applyOK(t, target, req, false)
	doc, err := parseWorkbuddyDocument(mustReadFile(t, path), true)
	if err != nil || len(doc.models) != 2 || !sameJSON(doc.models[0], wantUser) {
		t.Fatalf("unmanaged root array model not preserved: %v", err)
	}
	if !sameJSON(doc.models[1]["reasoning"], map[string]any{"supportedEfforts": []string{"max", "high", "xhigh"}}) {
		t.Fatalf("reasoning.supportedEfforts not mapped from levels: %v", doc.models[1]["reasoning"])
	}

	same := requestForTest(ports.AgentWorkbuddy, "key-1", "deepseek-flash")
	pSame, err := target.Plan(context.Background(), same)
	if err != nil || !slices.Equal(pSame.Conflicts, []string{"deepseek-flash"}) {
		t.Fatalf("unmanaged root array model not conflicting: %+v %v", pSame, err)
	}
	before := mustReadFile(t, path)
	if _, err := target.Apply(context.Background(), same, pSame.Revision, false); err == nil {
		t.Fatal("conflicting root array model applied without overwrite")
	}
	if !slices.Equal(mustReadFile(t, path), before) {
		t.Fatal("rejected conflict modified file")
	}

	// supportsReasoning is always true for workbuddy; efforts fall back when the catalog declares none.
	flat := requestForTest(ports.AgentWorkbuddy, "key-1", "new")
	flat.Models[0].SupportsReasoning = false
	flat.Models[0].ReasoningConfig = nil
	pFlat, err := target.Plan(context.Background(), flat)
	if err != nil || !slices.Equal(pFlat.Updated, []string{"new"}) {
		t.Fatalf("reasoning fallback change not detected: %+v %v", pFlat, err)
	}
	applyOK(t, target, flat, false)
	doc, err = parseWorkbuddyDocument(mustReadFile(t, path), true)
	if err != nil {
		t.Fatal(err)
	}
	if doc.models[1]["supportsReasoning"] != true || !sameJSON(doc.models[1]["reasoning"], map[string]any{"supportedEfforts": []string{"low", "high", "max"}}) {
		t.Fatalf("supportsReasoning not defaulted to true with fallback efforts: %v", doc.models[1])
	}
}
