package agentcfg

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"flow-router/internal/domain/catalog"
	"flow-router/internal/ports"
)

func minimaxPath(home string) string { return filepath.Join(home, ".minimax", "config.yaml") }

const minimaxUserFixture = `# MiniMax Code config
logLevel: info
provider:
  minimax:
    name: minimax
    npm: "@ai-sdk/openai-compatible"
    models:
      MiniMax-M4:
        name: MiniMax-M4
        limit:
          context: 512000
          output: 128000
        modalities:
          input: [text, image]
          output: [text]
    options:
      apiKey: "official-key"
      baseURL: "https://api.minimaxi.com/v1"
defaultModel: minimax/MiniMax-M4
memory:
  enabled: false # keep me
`

func minimaxParse(t *testing.T, data []byte) map[string]any {
	t.Helper()
	var root map[string]any
	if err := yaml.Unmarshal(data, &root); err != nil {
		t.Fatalf("minimax output is not valid YAML: %v\n%s", err, data)
	}
	return root
}

func minimaxFlow(t *testing.T, root map[string]any) map[string]any {
	t.Helper()
	custom, _ := root["custom_provider"].(map[string]any)
	flow, _ := custom["flow"].(map[string]any)
	if flow == nil {
		t.Fatal("custom_provider.flow missing")
	}
	return flow
}

func TestMiniMaxFreshCreatePreservesDocument(t *testing.T) {
	target, home, _ := newTestTarget(t)
	mustWriteFile(t, minimaxPath(home), minimaxUserFixture)
	mB := modelForTest("m-b")
	mB.SupportsReasoning, mB.SupportsVision = false, false
	mA := modelForTest("m-a")
	mA.ReasoningConfig = map[string]any{"levels": []any{map[string]any{"key": "medium"}, map[string]any{"key": "ultra"}}}
	req := requestForTest(ports.AgentMinimaxCode, "key-1", "m-a", "m-b")
	req.Models = []catalog.Model{mA, mB}

	preview, err := target.Plan(context.Background(), req)
	if err != nil || preview.Path != minimaxPath(home) || !slices.Equal(preview.Added, []string{"flow", "flow/m-a", "flow/m-b"}) {
		t.Fatalf("unexpected minimax preview: %+v %v", preview, err)
	}
	if preview.Files[0].Language != "yaml" {
		t.Fatalf("preview language = %q", preview.Files[0].Language)
	}
	root := minimaxParse(t, []byte(preview.Files[0].Content))
	if root["defaultModel"] != "minimax/MiniMax-M4" || root["logLevel"] != "info" {
		t.Fatalf("top-level keys not preserved: %v", root)
	}
	provider := root["provider"].(map[string]any)["minimax"].(map[string]any)
	if provider["options"].(map[string]any)["apiKey"] != "official-key" || len(provider["models"].(map[string]any)) != 1 {
		t.Fatal("managed provider tree modified")
	}
	flow := minimaxFlow(t, root)
	if flow["kind"] != "custom" || flow["enabled"] != true || flow["api"] != "openai-completions" || flow["name"] != "Flow Router" {
		t.Fatalf("flow provider fields mismatch: %v", flow)
	}
	options := flow["options"].(map[string]any)
	if options["baseURL"] != testOrigin+"/v1" || options["apiKey"] != testSecret {
		t.Fatalf("flow options mismatch: %v", options)
	}
	models := flow["models"].(map[string]any)
	ma := models["m-a"].(map[string]any)
	if ma["reasoning"] != true || !sameJSON(ma["thinking"].(map[string]any)["effortOptions"], []any{"medium", "ultra"}) {
		t.Fatalf("m-a reasoning mismatch (levels pass through in order): %v", ma)
	}
	if !sameJSON(ma["modalities"].(map[string]any)["input"], []any{"text", "image"}) || ma["limit"].(map[string]any)["context"] != 200000 {
		t.Fatalf("m-a limits/modalities mismatch: %v", ma)
	}
	mb := models["m-b"].(map[string]any)
	if _, ok := mb["reasoning"]; ok || !sameJSON(mb["modalities"].(map[string]any)["input"], []any{"text"}) {
		t.Fatalf("non-reasoning m-b must omit reasoning: %v", mb)
	}
	if !strings.Contains(preview.Files[0].Content, "# keep me") || !strings.Contains(preview.Files[0].Content, "# MiniMax Code config") {
		t.Fatal("comments must survive the yaml node round trip")
	}
	_, res := applyOK(t, target, req, false)
	if string(mustReadFile(t, res.BackupPath)) != minimaxUserFixture {
		t.Fatal("minimax backup mismatch")
	}
	assertPreviewFilesMatchWritten(t, preview, []string{minimaxPath(home)})
}

func TestMiniMaxRewritesManagedKeysAndRemovesOnlyManagedModels(t *testing.T) {
	target, home, _ := newTestTarget(t)
	path := minimaxPath(home)
	fixture := `defaultModel: magpie/devin/swe-2
custom_provider:
  magpie:
    name: magpie
    kind: custom
    enabled: true
    api: anthropic-messages
    options:
      apiKey: user-key
      baseURL: http://127.0.0.1:3425
    models:
      coding:
        name: coding
  flow:
    name: Flow Router
    kind: custom
    enabled: true
    api: openai-completions
    options:
      apiKey: ` + testSecret + `
      baseURL: ` + testOrigin + `/v1
      authMode: api-key
      headers:
        User-Agent: mine
    models:
      user-m:
        name: User M
        enabled: true
        limit:
          context: 1000
          output: 100
        modalities:
          input: [text]
          output: [text]
      a:
        name: Old A
        enabled: false
        limit:
          context: 1
          output: 1
        modalities:
          input: [text]
          output: [text]
`
	mustWriteFile(t, path, fixture)

	req := requestForTest(ports.AgentMinimaxCode, "key-1", "a", "new")
	preview, err := target.Plan(context.Background(), req)
	if err != nil || !slices.Equal(preview.Added, []string{"flow/new"}) || !slices.Equal(preview.Updated, []string{"flow/a"}) || !slices.Equal(preview.Conflicts, []string{"flow/a"}) {
		t.Fatalf("unexpected minimax preview: %+v %v", preview, err)
	}
	if _, err := target.Apply(context.Background(), req, preview.Revision, false); err == nil {
		t.Fatal("unmanaged conflicting model applied without overwrite")
	}
	if string(mustReadFile(t, path)) != fixture {
		t.Fatal("rejected apply modified config.yaml")
	}
	applyOK(t, target, req, true)
	root := minimaxParse(t, mustReadFile(t, path))
	if root["defaultModel"] != "magpie/devin/swe-2" {
		t.Fatal("defaultModel must stay untouched")
	}
	magpie := root["custom_provider"].(map[string]any)["magpie"].(map[string]any)
	if magpie["options"].(map[string]any)["apiKey"] != "user-key" || magpie["api"] != "anthropic-messages" {
		t.Fatal("unmanaged magpie provider modified")
	}
	flow := minimaxFlow(t, root)
	options := flow["options"].(map[string]any)
	if options["authMode"] != "api-key" || options["headers"].(map[string]any)["User-Agent"] != "mine" || options["apiKey"] != testSecret {
		t.Fatalf("flow options must keep unknown keys: %v", options)
	}
	models := flow["models"].(map[string]any)
	if models["user-m"].(map[string]any)["name"] != "User M" || models["user-m"].(map[string]any)["limit"].(map[string]any)["context"] != 1000 {
		t.Fatal("unmanaged model modified")
	}
	a := models["a"].(map[string]any)
	if a["enabled"] != true || a["name"] != "Model a" || a["limit"].(map[string]any)["context"] != 200000 || a["reasoning"] != true {
		t.Fatalf("managed model not rewritten: %v", a)
	}
	if models["new"] == nil {
		t.Fatal("new model missing")
	}

	keepA := requestForTest(ports.AgentMinimaxCode, "key-1", "a")
	pKeep, err := target.Plan(context.Background(), keepA)
	if err != nil || !slices.Equal(pKeep.Removed, []string{"flow/new"}) || len(pKeep.Conflicts) != 0 {
		t.Fatalf("deselected managed model not removed: %+v %v", pKeep, err)
	}
	applyOK(t, target, keepA, false)

	clear := requestForTest(ports.AgentMinimaxCode, "key-1")
	pClear, err := target.Plan(context.Background(), clear)
	if err != nil || !slices.Equal(pClear.Removed, []string{"flow/a"}) {
		t.Fatalf("provider with unmanaged models must survive clearing: %+v %v", pClear, err)
	}
	applyOK(t, target, clear, false)
	root = minimaxParse(t, mustReadFile(t, path))
	models = minimaxFlow(t, root)["models"].(map[string]any)
	if len(models) != 1 || models["user-m"] == nil {
		t.Fatalf("clear must keep unmanaged models only: %v", models)
	}
	if pIdle, err := target.Plan(context.Background(), clear); err != nil || len(pIdle.Added)+len(pIdle.Updated)+len(pIdle.Removed) != 0 {
		t.Fatalf("cleared state must be idle: %+v %v", pIdle, err)
	}
}

func TestMiniMaxRejectsMalformed(t *testing.T) {
	for _, fixture := range []string{
		"- a\n- b\n", "custom_provider: []\n", "custom_provider:\n  flow: []\n", "custom_provider:\n  flow:\n    models: []\n",
		"Custom_provider: {}\n", "custom_provider:\n  flow:\n    Models: {}\n", "a: 1\na: 2\n", "custom_provider:\n  flow:\n    options: x\n",
		"custom_provider:\n  flow:\n    options:\n      apiKey: a\n      apiKey: b\n",
		"custom_provider:\n  flow:\n    models:\n      a:\n        name: x\n        name: y\n",
	} {
		target, home, _ := newTestTarget(t)
		path := minimaxPath(home)
		mustWriteFile(t, path, fixture)
		if _, err := target.Plan(context.Background(), requestForTest(ports.AgentMinimaxCode, "key-1", "a")); err == nil {
			t.Fatalf("malformed minimax config accepted: %q", fixture)
		}
		if string(mustReadFile(t, path)) != fixture {
			t.Fatal("malformed minimax config modified")
		}
	}
}
