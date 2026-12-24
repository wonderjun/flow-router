package agentcfg

import (
	"context"
	"path/filepath"
	"slices"
	"testing"

	"flow-router/internal/domain/catalog"
	"flow-router/internal/ports"
)

func qoderPath(home string) string { return filepath.Join(home, ".qoder", "settings.json") }

func parseQoderOutput(t *testing.T, data []byte) map[string]any {
	t.Helper()
	root, err := decodeJSONRoot(data, maxConfigBytes)
	if err != nil {
		t.Fatalf("qoder output is not valid JSON: %v\n%s", err, data)
	}
	obj, _ := root.(map[string]any)
	return obj
}

func qoderFlow(t *testing.T, root map[string]any) map[string]any {
	t.Helper()
	providers, _ := root["providers"].(map[string]any)
	flow, _ := providers["flow"].(map[string]any)
	if flow == nil {
		t.Fatal("providers.flow missing")
	}
	return flow
}

func TestQoderFreshCreateWritesCanonicalCapabilities(t *testing.T) {
	target, home, _ := newTestTarget(t)
	mB := modelForTest("m-b")
	mB.SupportsReasoning, mB.SupportsToolCall, mB.SupportsVision = false, false, true
	mB.ReasoningConfig = map[string]any{"levels": []any{map[string]any{"key": "high"}}}
	mA := modelForTest("m-a")
	mA.ReasoningConfig = map[string]any{"levels": []any{
		map[string]any{"key": "minimal"}, map[string]any{"key": "low"}, map[string]any{"key": "bogus"}, map[string]any{"key": "xhigh"}, map[string]any{"key": "max"},
	}}
	req := requestForTest(ports.AgentQoder, "key-1", "m-a", "m-b")
	req.Models = []catalog.Model{mA, mB}

	preview, err := target.Plan(context.Background(), req)
	if err != nil || preview.Path != qoderPath(home) || !slices.Equal(preview.Added, []string{"flow", "flow/m-a", "flow/m-b"}) {
		t.Fatalf("unexpected qoder preview: %+v %v", preview, err)
	}
	root := parseQoderOutput(t, []byte(preview.Files[0].Content))
	if _, ok := root["model"]; ok {
		t.Fatal("qoder default model written unexpectedly")
	}
	flow := qoderFlow(t, root)
	if flow["apiKey"] != testSecret || flow["baseUrl"] != testOrigin+"/v1" || flow["displayName"] != "Flow Router" || flow["protocol"] != "openai" || flow["model"] != "m-a" {
		t.Fatalf("provider fields mismatch: %v", flow)
	}
	if flow["firstPayloadTimeoutMs"].(interface{ String() string }).String() != "600000" || flow["streamIdleTimeoutMs"].(interface{ String() string }).String() != "600000" {
		t.Fatalf("timeouts mismatch: %v", flow)
	}
	models := flow["models"].([]any)
	ma := models[0].(map[string]any)
	if ma["model"] != "m-a" || ma["contextWindow"].(interface{ String() string }).String() != "200000" {
		t.Fatalf("m-a entry mismatch: %v", ma)
	}
	capsA := ma["capabilities"].(map[string]any)
	if capsA["tools"] != true || capsA["vision"] != true {
		t.Fatalf("m-a capabilities mismatch: %v", capsA)
	}
	if !sameJSON(capsA["thinking"], map[string]any{"modes": []any{"enabled"}, "supportsEffort": true, "supportedEffortLevels": []any{"low", "xhigh", "max"}}) {
		t.Fatalf("m-a thinking mismatch (efforts must filter to qoder levels): %v", capsA["thinking"])
	}
	mb := models[1].(map[string]any)
	capsB := mb["capabilities"].(map[string]any)
	if capsB["tools"] != false || capsB["vision"] != true {
		t.Fatalf("m-b capabilities mismatch: %v", capsB)
	}
	if !sameJSON(capsB["thinking"], map[string]any{"modes": []any{}, "supportsEffort": false, "supportedEffortLevels": []any{}}) {
		t.Fatalf("non-reasoning thinking must be the canonical disabled shape: %v", capsB["thinking"])
	}
	_, res := applyOK(t, target, req, false)
	if res.BackupPath != "" || res.Path != qoderPath(home) {
		t.Fatalf("unexpected first result: %+v", res)
	}
	assertPreviewFilesMatchWritten(t, preview, []string{qoderPath(home)})
}

func TestQoderPreservesUnmanagedAndHandlesConflicts(t *testing.T) {
	target, home, _ := newTestTarget(t)
	path := qoderPath(home)
	fixture := `{
  "model": {"name": "magpie/devin/swe-2"},
  "providers": {
    "magpie": {"apiKey": "user-key", "baseUrl": "http://127.0.0.1:3425/v1", "displayName": "magpie", "protocol": "openai", "model": "devin/swe-2",
      "models": [{"model": "devin/swe-2", "displayName": "Devin", "contextWindow": 512000, "maxOutputTokens": 100000, "capabilities": {"tools": true, "vision": true, "thinking": {"modes": ["enabled"], "requiresBudgetForEnabled": false, "supportedEffortLevels": ["low"], "supportsEffort": true}}}]},
    "flow": {"apiKey": "` + testSecret + `", "baseUrl": "` + testOrigin + `/v1", "displayName": "Flow Router", "protocol": "openai", "model": "user-m",
      "firstPayloadTimeoutMs": 600000, "streamIdleTimeoutMs": 600000,
      "models": [
        {"model": "user-m", "displayName": "User M", "contextWindow": 1000, "maxOutputTokens": 100, "capabilities": {"tools": false, "vision": false, "thinking": {"modes": [], "supportsEffort": false, "supportedEffortLevels": []}}},
        {"model": "a", "displayName": "Old A", "contextWindow": 1, "maxOutputTokens": 1, "capabilities": {"tools": true, "vision": false, "thinking": {"modes": ["enabled"], "supportsEffort": true, "supportedEffortLevels": ["low"]}}}
      ]}
  },
  "enabledPlugins": {"qoder-memory@qoderapp-bundler": true}
}`
	mustWriteFile(t, path, fixture)
	wantUserM := map[string]any{"model": "user-m", "displayName": "User M", "contextWindow": 1000, "maxOutputTokens": 100,
		"capabilities": map[string]any{"tools": false, "vision": false, "thinking": map[string]any{"modes": []any{}, "supportsEffort": false, "supportedEffortLevels": []any{}}}}

	req := requestForTest(ports.AgentQoder, "key-1", "a", "new")
	preview, err := target.Plan(context.Background(), req)
	if err != nil || !slices.Equal(preview.Added, []string{"flow/new"}) || !slices.Equal(preview.Updated, []string{"flow", "flow/a"}) || !slices.Equal(preview.Conflicts, []string{"flow", "flow/a"}) {
		t.Fatalf("unexpected qoder preview (unmanaged provider default model change must conflict too): %+v %v", preview, err)
	}
	if _, err := target.Apply(context.Background(), req, preview.Revision, false); err == nil {
		t.Fatal("unmanaged conflicting model applied without overwrite")
	}
	if string(mustReadFile(t, path)) != fixture {
		t.Fatal("rejected apply modified settings.json")
	}
	_, res := applyOK(t, target, req, true)
	if string(mustReadFile(t, res.BackupPath)) != fixture {
		t.Fatal("qoder backup mismatch")
	}
	root := parseQoderOutput(t, mustReadFile(t, path))
	if !sameJSON(root["model"], map[string]any{"name": "magpie/devin/swe-2"}) || !sameJSON(root["enabledPlugins"], map[string]any{"qoder-memory@qoderapp-bundler": true}) {
		t.Fatalf("top-level keys not preserved: %v", root)
	}
	providers := root["providers"].(map[string]any)
	if providers["magpie"].(map[string]any)["apiKey"] != "user-key" {
		t.Fatal("unmanaged magpie provider modified")
	}
	flow := providers["flow"].(map[string]any)
	if flow["model"] != "a" {
		t.Fatalf("provider default model must follow first selection: %v", flow["model"])
	}
	models := flow["models"].([]any)
	if len(models) != 3 || !sameJSON(models[0], wantUserM) || models[1].(map[string]any)["displayName"] != "Model a" || models[2].(map[string]any)["model"] != "new" {
		t.Fatalf("models merged wrong (order must be preserved): %v", models)
	}

	keepA := requestForTest(ports.AgentQoder, "key-1", "a")
	pKeep, err := target.Plan(context.Background(), keepA)
	if err != nil || !slices.Equal(pKeep.Removed, []string{"flow/new"}) || len(pKeep.Conflicts) != 0 {
		t.Fatalf("deselected managed model not removed: %+v %v", pKeep, err)
	}
	applyOK(t, target, keepA, false)

	clear := requestForTest(ports.AgentQoder, "key-1")
	pClear, err := target.Plan(context.Background(), clear)
	if err != nil || !slices.Equal(pClear.Removed, []string{"flow/a"}) {
		t.Fatalf("provider with unmanaged models must survive clearing: %+v %v", pClear, err)
	}
	applyOK(t, target, clear, false)
	root = parseQoderOutput(t, mustReadFile(t, path))
	models = qoderFlow(t, root)["models"].([]any)
	if len(models) != 1 || !sameJSON(models[0], wantUserM) {
		t.Fatalf("unmanaged model lost on clear: %v", models)
	}
	if pIdle, err := target.Plan(context.Background(), clear); err != nil || len(pIdle.Added)+len(pIdle.Updated)+len(pIdle.Removed) != 0 {
		t.Fatalf("cleared state must be idle: %+v %v", pIdle, err)
	}
}

func TestQoderRejectsMalformed(t *testing.T) {
	for _, fixture := range []string{
		`[]`, `{"providers":[]}`, `{"providers":{"flow":[]}}`, `{"providers":{"flow":{"models":{}}}}`,
		`{"Providers":{}}`, `{"providers":{"flow":{"Models":[]}}}`,
	} {
		target, home, _ := newTestTarget(t)
		path := qoderPath(home)
		mustWriteFile(t, path, fixture)
		if _, err := target.Plan(context.Background(), requestForTest(ports.AgentQoder, "key-1", "a")); err == nil {
			t.Fatalf("malformed qoder config accepted: %s", fixture)
		}
		if string(mustReadFile(t, path)) != fixture {
			t.Fatal("malformed qoder config modified")
		}
	}
}
