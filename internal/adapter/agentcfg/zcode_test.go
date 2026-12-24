package agentcfg

import (
	"context"
	"encoding/json"
	"path/filepath"
	"slices"
	"testing"

	"flow-router/internal/domain/catalog"
	"flow-router/internal/ports"
)

func zcodePath(home string) string {
	return filepath.Join(home, ".zcode", "v2", "provider_config.json")
}

func parseZCodeOutput(t *testing.T, data []byte) map[string]any {
	t.Helper()
	root, err := decodeJSONRoot(data, maxConfigBytes)
	if err != nil {
		t.Fatalf("zcode output is not valid JSON: %v\n%s", err, data)
	}
	obj, _ := root.(map[string]any)
	return obj
}

func zcodeRules(t *testing.T, root map[string]any) (providers, models []any) {
	t.Helper()
	cfg := root["config"].(map[string]any)
	providers = cfg["providerConfigRules"].(map[string]any)["providerRules"].([]any)
	models = cfg["modelConfigRules"].(map[string]any)["providerModelRules"].([]any)
	return providers, models
}

func zcodeProviderRule(t *testing.T, providers []any) map[string]any {
	t.Helper()
	for _, raw := range providers {
		rule := raw.(map[string]any)
		if rule["providerId"] == "flow" {
			return rule
		}
	}
	t.Fatal("flow provider rule missing")
	return nil
}

func TestZCodeFreshCreateWritesSchemaSkeleton(t *testing.T) {
	target, home, _ := newTestTarget(t)
	mB := modelForTest("m-b")
	mB.SupportsReasoning, mB.SupportsVision = false, false
	mA := modelForTest("m-a")
	mA.ReasoningConfig = map[string]any{"levels": []any{map[string]any{"key": "minimal"}, map[string]any{"key": "high"}, map[string]any{"key": "max"}}}
	req := requestForTest(ports.AgentZCode, "key-1", "m-a", "m-b")
	req.Models = []catalog.Model{mA, mB}

	preview, err := target.Plan(context.Background(), req)
	if err != nil || preview.Path != zcodePath(home) || !slices.Equal(preview.Added, []string{"flow", "flow/m-a", "flow/m-b"}) {
		t.Fatalf("unexpected zcode preview: %+v %v", preview, err)
	}
	root := parseZCodeOutput(t, []byte(preview.Files[0].Content))
	if root["schemaVersion"].(json.Number).String() != "1" {
		t.Fatalf("schemaVersion = %v", root["schemaVersion"])
	}
	cfg := root["config"].(map[string]any)
	if _, ok := cfg["defaultModelSelection"]; ok {
		t.Fatal("zcode default model selection written unexpectedly")
	}
	providers, models := zcodeRules(t, root)
	if len(providers) != 1 {
		t.Fatalf("provider rules = %v", providers)
	}
	rule := zcodeProviderRule(t, providers)
	pc := rule["config"].(map[string]any)
	access := pc["access"].(map[string]any)
	api := pc["api"].(map[string]any)
	if rule["providerName"] != "Flow Router" || rule["enabled"] != true || access["type"] != "api-key" || access["apiKey"] != testSecret ||
		api["type"] != "openai-chat-completions" || api["baseUrl"] != testOrigin+"/v1" || pc["group"] != "standard-personal" {
		t.Fatalf("flow provider rule mismatch: %v", rule)
	}
	if !sameJSON(pc["personalModelIds"], []any{"m-a", "m-b"}) || !sameJSON(pc["modelOrder"], []any{"m-a", "m-b"}) {
		t.Fatalf("personalModelIds/modelOrder mismatch: %v", pc)
	}
	if len(models) != 2 {
		t.Fatalf("model rules = %v", models)
	}
	ma := models[0].(map[string]any)
	mc := ma["config"].(map[string]any)
	if ma["providerId"] != "flow" || ma["modelId"] != "m-a" || mc["properties"].(map[string]any)["contextWindow"].(json.Number).String() != "200000" ||
		mc["properties"].(map[string]any)["inputFormat"].(map[string]any)["supportsImage"] != true {
		t.Fatalf("m-a rule mismatch: %v", ma)
	}
	specs := mc["optionSpecs"].(map[string]any)
	if specs["maxOutputTokens"].(map[string]any)["max"].(json.Number).String() != "64000" {
		t.Fatalf("m-a maxOutputTokens mismatch: %v", specs)
	}
	if !sameJSON(specs["reasoningLevel"].(map[string]any)["values"], []any{"high", "max"}) {
		t.Fatalf("m-a reasoningLevel must filter to zcode efforts: %v", specs["reasoningLevel"])
	}
	mb := models[1].(map[string]any)
	mbc := mb["config"].(map[string]any)
	if _, ok := mbc["optionSpecs"].(map[string]any)["reasoningLevel"]; ok || mbc["properties"].(map[string]any)["inputFormat"].(map[string]any)["supportsImage"] != false {
		t.Fatalf("non-reasoning m-b must omit reasoningLevel: %v", mb)
	}
	mcr := cfg["modelConfigRules"].(map[string]any)
	if !sameJSON(mcr["manualProviderModelRules"], []any{}) {
		t.Fatalf("manual rules array must be kept: %v", mcr)
	}
	_, res := applyOK(t, target, req, false)
	if res.BackupPath != "" || res.Path != zcodePath(home) {
		t.Fatalf("unexpected first result: %+v", res)
	}
	assertPreviewFilesMatchWritten(t, preview, []string{zcodePath(home)})
}

func TestZCodePreservesOtherRulesAndHandlesConflicts(t *testing.T) {
	target, home, _ := newTestTarget(t)
	path := zcodePath(home)
	fixture := `{
  "schemaVersion": 1,
  "config": {
    "providerConfigRules": {"providerRules": [
      {"providerId": "magpie", "providerName": "magpie", "enabled": true, "config": {"group": "standard-personal", "access": {"type": "api-key", "apiKey": "user-key"}, "api": {"type": "anthropic-messages", "baseUrl": "http://127.0.0.1:3425"}, "personalModelIds": ["coding"], "modelOrder": ["coding"]}},
      {"providerId": "flow", "providerName": "Flow Router", "enabled": true, "config": {"group": "standard-personal", "access": {"type": "api-key", "apiKey": "` + testSecret + `"}, "api": {"type": "openai-chat-completions", "baseUrl": "` + testOrigin + `/v1"}, "personalModelIds": ["user-m", "a", "manual-m"], "modelOrder": ["user-m", "a", "manual-m"], "logo": {"type": "builtin", "key": "zai"}}}
    ]},
    "modelConfigRules": {
      "providerModelRules": [
        {"providerId": "magpie", "modelId": "coding", "config": {"properties": {"contextWindow": 1}}},
        {"providerId": "flow", "modelId": "user-m", "config": {"properties": {"contextWindow": 1000}, "optionSpecs": {"maxOutputTokens": {"max": 100}}}},
        {"providerId": "flow", "modelId": "a", "config": {"properties": {"contextWindow": 1, "supportsNativeWebSearch": true}, "optionSpecs": {"maxOutputTokens": {"max": 1}}}}
      ],
      "manualProviderModelRules": [
        {"providerId": "flow", "modelId": "manual-m", "config": {"properties": {"contextWindow": 4096}}}
      ]
    },
    "providerOrder": ["magpie", "flow"],
    "defaultModelSelection": {"providerId": "magpie", "modelId": "coding"}
  }
}`
	mustWriteFile(t, path, fixture)
	wantManual := map[string]any{"providerId": "flow", "modelId": "manual-m", "config": map[string]any{"properties": map[string]any{"contextWindow": 4096}}}

	req := requestForTest(ports.AgentZCode, "key-1", "a", "new", "manual-m")
	preview, err := target.Plan(context.Background(), req)
	if err != nil || !slices.Equal(preview.Added, []string{"flow/new"}) || !slices.Equal(preview.Updated, []string{"flow/a"}) || !slices.Equal(preview.Conflicts, []string{"flow/a"}) {
		t.Fatalf("unexpected zcode preview (manual rule must be skipped, unmanaged a must conflict): %+v %v", preview, err)
	}
	if _, err := target.Apply(context.Background(), req, preview.Revision, false); err == nil {
		t.Fatal("unmanaged conflicting rule applied without overwrite")
	}
	if string(mustReadFile(t, path)) != fixture {
		t.Fatal("rejected apply modified provider_config.json")
	}
	_, res := applyOK(t, target, req, true)
	if string(mustReadFile(t, res.BackupPath)) != fixture {
		t.Fatal("zcode backup mismatch")
	}
	root := parseZCodeOutput(t, mustReadFile(t, path))
	cfg := root["config"].(map[string]any)
	if !sameJSON(cfg["providerOrder"], []any{"magpie", "flow"}) || !sameJSON(cfg["defaultModelSelection"], map[string]any{"providerId": "magpie", "modelId": "coding"}) {
		t.Fatalf("providerOrder/defaultModelSelection not preserved: %v", cfg)
	}
	providers, models := zcodeRules(t, root)
	if providers[0].(map[string]any)["config"].(map[string]any)["access"].(map[string]any)["apiKey"] != "user-key" {
		t.Fatal("unmanaged magpie provider modified")
	}
	flow := zcodeProviderRule(t, providers)
	fc := flow["config"].(map[string]any)
	if !sameJSON(fc["personalModelIds"], []any{"user-m", "a", "manual-m", "new"}) || fc["logo"].(map[string]any)["key"] != "zai" {
		t.Fatalf("flow personalModelIds or unknown fields wrong: %v", fc)
	}
	if models[0].(map[string]any)["providerId"] != "magpie" || models[1].(map[string]any)["config"].(map[string]any)["properties"].(map[string]any)["contextWindow"].(json.Number).String() != "1000" {
		t.Fatalf("other/unmanaged model rules modified: %v", models)
	}
	a := models[2].(map[string]any)
	ac := a["config"].(map[string]any)
	if ac["properties"].(map[string]any)["contextWindow"].(json.Number).String() != "200000" || ac["properties"].(map[string]any)["supportsNativeWebSearch"] != true {
		t.Fatalf("overwritten rule must keep unknown fields: %v", a)
	}
	if !sameJSON(cfg["modelConfigRules"].(map[string]any)["manualProviderModelRules"].([]any)[0], wantManual) {
		t.Fatal("manual rule modified")
	}

	keepA := requestForTest(ports.AgentZCode, "key-1", "a")
	pKeep, err := target.Plan(context.Background(), keepA)
	if err != nil || !slices.Equal(pKeep.Removed, []string{"flow/new"}) || len(pKeep.Conflicts) != 0 {
		t.Fatalf("deselected managed rule not removed: %+v %v", pKeep, err)
	}
	applyOK(t, target, keepA, false)

	clear := requestForTest(ports.AgentZCode, "key-1")
	pClear, err := target.Plan(context.Background(), clear)
	if err != nil || !slices.Equal(pClear.Removed, []string{"flow/a"}) {
		t.Fatalf("provider with unmanaged models must survive clearing: %+v %v", pClear, err)
	}
	applyOK(t, target, clear, false)
	root = parseZCodeOutput(t, mustReadFile(t, path))
	providers, models = zcodeRules(t, root)
	fc = zcodeProviderRule(t, providers)["config"].(map[string]any)
	if !sameJSON(fc["personalModelIds"], []any{"user-m", "manual-m"}) || len(models) != 2 {
		t.Fatalf("clear must keep unmanaged models only: %v / %v", fc, models)
	}
	if pIdle, err := target.Plan(context.Background(), clear); err != nil || len(pIdle.Added)+len(pIdle.Updated)+len(pIdle.Removed) != 0 {
		t.Fatalf("cleared state must be idle: %+v %v", pIdle, err)
	}
}

func TestZCodeRejectsMalformed(t *testing.T) {
	for _, fixture := range []string{
		`[]`, `{"config":[]}`, `{"config":{"providerConfigRules":[]}}`, `{"config":{"providerConfigRules":{"providerRules":{}}}}`,
		`{"config":{"providerConfigRules":{"providerRules":["x"]}}}`,
		`{"config":{"providerConfigRules":{"providerRules":[{"providerId":"flow"},{"providerId":"flow"}]}}}`,
		`{"config":{"modelConfigRules":{"providerModelRules":{}}}}`,
	} {
		target, home, _ := newTestTarget(t)
		path := zcodePath(home)
		mustWriteFile(t, path, fixture)
		if _, err := target.Plan(context.Background(), requestForTest(ports.AgentZCode, "key-1", "a")); err == nil {
			t.Fatalf("malformed zcode config accepted: %s", fixture)
		}
		if string(mustReadFile(t, path)) != fixture {
			t.Fatal("malformed zcode config modified")
		}
	}
}

func TestZCodeManualRuleStillListsModelAndOrphanRuleKeepsProvider(t *testing.T) {
	target, home, _ := newTestTarget(t)
	path := zcodePath(home)
	fixture := `{"schemaVersion": 2, "config": {
  "providerConfigRules": {"providerRules": [
    {"providerId": "flow", "providerName": "Flow Router", "enabled": true, "config": {"group": "standard-personal", "access": {"type": "api-key", "apiKey": "` + testSecret + `"}, "api": {"type": "openai-chat-completions", "baseUrl": "` + testOrigin + `/v1"}, "personalModelIds": ["a"], "modelOrder": ["a"]}}
  ]},
  "modelConfigRules": {
    "providerModelRules": [
      {"providerId": "flow", "modelId": "a", "config": {"properties": {"contextWindow": 200000}, "optionSpecs": {"maxOutputTokens": {"max": 64000}}}},
      {"providerId": "flow", "modelId": "orphan", "config": {"properties": {"contextWindow": 4096}}}
    ],
    "manualProviderModelRules": [
      {"providerId": "flow", "modelId": "manual-m", "config": {"properties": {"contextWindow": 8192}}}
    ]
  }
}}`
	mustWriteFile(t, path, fixture)

	// 选中 manual 规则覆盖的模型：不建规则，但必须进入 personalModelIds/modelOrder；同时把 a 变为托管项。
	both := requestForTest(ports.AgentZCode, "key-1", "a", "manual-m")
	preview, err := target.Plan(context.Background(), both)
	if err != nil || !slices.Equal(preview.Updated, []string{"flow/a"}) || !slices.Equal(preview.Conflicts, []string{"flow/a"}) {
		t.Fatalf("manual-backed model must not create a rule or count as added: %+v %v", preview, err)
	}
	applyOK(t, target, both, true)
	root := parseZCodeOutput(t, mustReadFile(t, path))
	if root["schemaVersion"].(json.Number).String() != "2" {
		t.Fatal("schemaVersion must be preserved, never rewritten")
	}
	providers, models := zcodeRules(t, root)
	fc := zcodeProviderRule(t, providers)["config"].(map[string]any)
	if !sameJSON(fc["personalModelIds"], []any{"a", "manual-m"}) || !sameJSON(fc["modelOrder"], []any{"a", "manual-m"}) {
		t.Fatalf("manual-backed model must be listed exactly once: %v", fc)
	}
	if len(models) != 2 {
		t.Fatalf("manual-backed model must not add a providerModelRule: %v", models)
	}

	// 清空：托管 a 被移除，但未托管的孤儿规则（不在 personalModelIds）必须让 provider 存活。
	clear := requestForTest(ports.AgentZCode, "key-1")
	pClear, err := target.Plan(context.Background(), clear)
	if err != nil || !slices.Equal(pClear.Removed, []string{"flow/a"}) {
		t.Fatalf("orphan unmanaged rule must keep the provider: %+v %v", pClear, err)
	}
	applyOK(t, target, clear, false)
	root = parseZCodeOutput(t, mustReadFile(t, path))
	providers, models = zcodeRules(t, root)
	if len(providers) != 1 || len(models) != 1 || models[0].(map[string]any)["modelId"] != "orphan" {
		t.Fatalf("provider must survive with the unmanaged orphan rule intact: %v / %v", providers, models)
	}
}
