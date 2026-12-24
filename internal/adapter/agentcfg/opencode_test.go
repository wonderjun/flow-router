package agentcfg

import (
	"bytes"
	"context"
	"path/filepath"
	"slices"
	"testing"

	"flow-router/internal/ports"
)

func openCodePath(home, name string) string {
	return filepath.Join(home, ".config", "opencode", name)
}

func parseOpenCodeOutput(t *testing.T, data []byte) map[string]any {
	t.Helper()
	root, err := decodeJSONRoot(data, maxConfigBytes)
	if err != nil {
		t.Fatalf("opencode output is not strict JSON: %v\n%s", err, data)
	}
	obj, _ := root.(map[string]any)
	return obj
}

func openCodeFlow(t *testing.T, root map[string]any) map[string]any {
	t.Helper()
	providers, _ := root["providers"].(map[string]any)
	flow, _ := providers["flow"].(map[string]any)
	if flow == nil {
		t.Fatal("providers.flow missing")
	}
	return flow
}

func TestOpenCodeFreshCreate(t *testing.T) {
	target, home, _ := newTestTarget(t)
	req := requestForTest(ports.AgentOpenCode, "key-1", "m-a", "m-b")
	preview, err := target.Plan(context.Background(), req)
	if err != nil || preview.Path != openCodePath(home, "opencode.json") {
		t.Fatalf("unexpected opencode preview: %+v %v", preview, err)
	}
	if !slices.Equal(preview.Added, []string{"flow", "flow/m-a", "flow/m-b"}) || len(preview.Conflicts) != 0 {
		t.Fatalf("unexpected opencode diff: %+v", preview)
	}
	if len(preview.Files) != 1 || preview.Files[0].Language != "json" {
		t.Fatalf("unexpected opencode preview files: %+v", preview.Files)
	}
	root := parseOpenCodeOutput(t, []byte(preview.Files[0].Content))
	if _, ok := root["model"]; ok {
		t.Fatal("opencode default model written unexpectedly")
	}
	flow := openCodeFlow(t, root)
	if flow["name"] != "Flow Router" {
		t.Fatalf("provider name = %v", flow["name"])
	}
	if _, ok := flow["package"]; ok {
		t.Fatal("package must stay unset so OpenCode defaults to openai-compatible")
	}
	settings := flow["settings"].(map[string]any)
	if settings["baseURL"] != testOrigin+"/v1" || settings["apiKey"] != testSecret {
		t.Fatalf("provider settings mismatch: %v", settings)
	}
	models := flow["models"].(map[string]any)
	if len(models) != 2 {
		t.Fatalf("models = %v", models)
	}
	ma := models["m-a"].(map[string]any)
	if ma["name"] != "Model m-a" || !sameJSON(ma["limit"], map[string]any{"context": 200000, "output": 64000}) {
		t.Fatalf("m-a entry mismatch: %v", ma)
	}
	_, res := applyOK(t, target, req, false)
	if res.BackupPath != "" || res.Path != openCodePath(home, "opencode.json") || res.Added != 3 {
		t.Fatalf("unexpected first result: %+v", res)
	}
	assertPreviewFilesMatchWritten(t, preview, []string{openCodePath(home, "opencode.json")})
}

func TestOpenCodeJsoncAlternatePreservesUnmanagedAndConflicts(t *testing.T) {
	target, home, _ := newTestTarget(t)
	path := openCodePath(home, "opencode.jsonc")
	fixture := `{
  // user config with comments and trailing commas
  "$schema": "https://opencode.ai/config.json",
  "model": "magpie/devin/swe-2",
  "providers": {
    "magpie": {"name": "magpie", "package": "aisdk:@ai-sdk/openai-compatible", "settings": {"apiKey": "user-key", "baseURL": "http://127.0.0.1:3425/v1"}},
    "flow": {
      "name": "Flow Router",
      "package": "@ai-sdk/openai-compatible",
      "settings": {"baseURL": "` + testOrigin + `/v1", "apiKey": "` + testSecret + `", "headers": {"X-Trace": "on"}},
      "models": {
        "user-m": {"name": "User M", "limit": {"context": 1000, "output": 100}},
        "a": {"name": "Old A", "limit": {"context": 1, "output": 1}},
      },
    },
  },
}`
	mustWriteFile(t, path, fixture)
	wantUserM := map[string]any{"name": "User M", "limit": map[string]any{"context": 1000, "output": 100}}

	status, err := target.Inspect(context.Background(), ports.AgentLocation{Agent: ports.AgentOpenCode})
	if err != nil || !status.Exists || status.Path != path {
		t.Fatalf("inspect must resolve to the jsonc file: %+v %v", status, err)
	}

	req := requestForTest(ports.AgentOpenCode, "key-1", "a", "new")
	preview, err := target.Plan(context.Background(), req)
	if err != nil || !slices.Equal(preview.Added, []string{"flow/new"}) || !slices.Equal(preview.Updated, []string{"flow/a"}) || !slices.Equal(preview.Conflicts, []string{"flow/a"}) {
		t.Fatalf("unexpected jsonc preview: %+v %v", preview, err)
	}
	if preview.Path != path {
		t.Fatalf("preview path = %q, want %q", preview.Path, path)
	}
	if _, err := target.Apply(context.Background(), req, preview.Revision, false); err == nil {
		t.Fatal("unmanaged conflicting model applied without overwrite")
	}
	if string(mustReadFile(t, path)) != fixture || pathExists(path+".bak") {
		t.Fatal("rejected apply modified or backed up the jsonc file")
	}

	_, res := applyOK(t, target, req, true)
	if res.BackupPath != path+".bak" || string(mustReadFile(t, res.BackupPath)) != fixture {
		t.Fatal("jsonc backup mismatch")
	}
	written := mustReadFile(t, path)
	if string(written) == fixture || bytes.Contains(written, []byte("// user config")) {
		t.Fatal("comments must be dropped on write")
	}
	assertPreviewFilesMatchWritten(t, preview, []string{path})
	root := parseOpenCodeOutput(t, written)
	if root["$schema"] != "https://opencode.ai/config.json" || root["model"] != "magpie/devin/swe-2" {
		t.Fatalf("top-level keys not preserved: %v", root)
	}
	providers := root["providers"].(map[string]any)
	magpie := providers["magpie"].(map[string]any)
	if magpie["package"] != "aisdk:@ai-sdk/openai-compatible" || magpie["settings"].(map[string]any)["apiKey"] != "user-key" {
		t.Fatal("unmanaged magpie provider modified")
	}
	flow := providers["flow"].(map[string]any)
	if flow["package"] != "@ai-sdk/openai-compatible" || flow["settings"].(map[string]any)["headers"].(map[string]any)["X-Trace"] != "on" {
		t.Fatalf("flow provider unknown fields not preserved: %v", flow)
	}
	models := flow["models"].(map[string]any)
	if !sameJSON(models["user-m"], wantUserM) || models["a"].(map[string]any)["name"] != "Model a" || models["new"] == nil {
		t.Fatalf("models merged wrong: %v", models)
	}

	keepA := requestForTest(ports.AgentOpenCode, "key-1", "a")
	pKeep, err := target.Plan(context.Background(), keepA)
	if err != nil || !slices.Equal(pKeep.Removed, []string{"flow/new"}) || len(pKeep.Conflicts) != 0 {
		t.Fatalf("deselected managed model not removed: %+v %v", pKeep, err)
	}
	applyOK(t, target, keepA, false)
	root = parseOpenCodeOutput(t, mustReadFile(t, path))
	models = openCodeFlow(t, root)["models"].(map[string]any)
	if len(models) != 2 || models["new"] != nil || !sameJSON(models["user-m"], wantUserM) {
		t.Fatalf("clear should only drop managed models: %v", models)
	}

	clear := requestForTest(ports.AgentOpenCode, "key-1")
	pClear, err := target.Plan(context.Background(), clear)
	if err != nil || !slices.Equal(pClear.Removed, []string{"flow/a"}) {
		t.Fatalf("provider with unmanaged models must survive clearing: %+v %v", pClear, err)
	}
	applyOK(t, target, clear, false)
	root = parseOpenCodeOutput(t, mustReadFile(t, path))
	models = openCodeFlow(t, root)["models"].(map[string]any)
	if len(models) != 1 || !sameJSON(models["user-m"], wantUserM) {
		t.Fatalf("unmanaged model lost on clear: %v", models)
	}
	if pIdle, err := target.Plan(context.Background(), clear); err != nil || len(pIdle.Added)+len(pIdle.Updated)+len(pIdle.Removed) != 0 {
		t.Fatalf("cleared state must be idle: %+v %v", pIdle, err)
	}

	again := requestForTest(ports.AgentOpenCode, "key-1", "user-m")
	pUser, err := target.Plan(context.Background(), again)
	if err != nil || !slices.Equal(pUser.Conflicts, []string{"flow/user-m"}) {
		t.Fatalf("selecting unmanaged model must conflict: %+v %v", pUser, err)
	}
}

func TestOpenCodeExternalEditBecomesConflict(t *testing.T) {
	target, home, _ := newTestTarget(t)
	path := openCodePath(home, "opencode.json")
	req := requestForTest(ports.AgentOpenCode, "key-1", "a")
	applyOK(t, target, req, false)
	root := parseOpenCodeOutput(t, mustReadFile(t, path))
	openCodeFlow(t, root)["models"].(map[string]any)["a"].(map[string]any)["name"] = "Human Renamed"
	data, err := marshalJSONObject(root)
	if err != nil {
		t.Fatal(err)
	}
	mustWriteFile(t, path, string(data))

	p, err := target.Plan(context.Background(), req)
	if err != nil || !slices.Equal(p.Conflicts, []string{"flow/a"}) || !slices.Equal(p.Updated, []string{"flow/a"}) {
		t.Fatalf("externally edited managed model must conflict: %+v %v", p, err)
	}
}

func TestOpenCodeRejectsMalformed(t *testing.T) {
	for _, fixture := range []string{
		`[]`, `{"a":1} trailing`, `{"providers":[]}`, `{"providers":{"flow":[]}}`,
		`{"providers":{"flow":{"models":[]}}}`, `{"providers":{"flow":{"models":{"a":1}}}}`,
		`{"Providers":{}}`, `{"providers":{"flow":{"Models":{}}}}`,
	} {
		target, home, _ := newTestTarget(t)
		path := openCodePath(home, "opencode.json")
		mustWriteFile(t, path, fixture)
		if _, err := target.Plan(context.Background(), requestForTest(ports.AgentOpenCode, "key-1", "a")); err == nil {
			t.Fatalf("malformed opencode config accepted: %s", fixture)
		}
		if string(mustReadFile(t, path)) != fixture {
			t.Fatal("malformed opencode config modified")
		}
	}
}

func TestStripJSONC(t *testing.T) {
	cases := map[string]any{
		`{"a":1}`:                                 map[string]any{"a": 1},
		"{// line\n\"a\": 1 // trailing\n}":       map[string]any{"a": 1},
		"{/* block\n   spans */\"a\":1,}":         map[string]any{"a": 1},
		`{"a":"// not a comment /* x */","b":2,}`: map[string]any{"a": "// not a comment /* x */", "b": 2},
		`{"a":"escaped \" // still string"}`:      map[string]any{"a": `escaped " // still string`},
		`{"a":[1,2,],"b":{"c":3,},}`:              map[string]any{"a": []any{1, 2}, "b": map[string]any{"c": 3}},
		`{"a":1 /* between */ , }`:                map[string]any{"a": 1},
	}
	for src, want := range cases {
		root, err := decodeJSONRoot(stripJSONC([]byte(src)), maxConfigBytes)
		if err != nil || !sameJSON(root, want) {
			t.Fatalf("stripJSONC(%q) = %v, %v; want %v", src, root, err, want)
		}
	}
	if _, err := decodeJSONRoot(stripJSONC([]byte(`{"a":/* unterminated`)), maxConfigBytes); err == nil {
		t.Fatal("unterminated comment accepted")
	}
}

func TestOpenCodeBothFilesPreferJsonAndSkipAltBackup(t *testing.T) {
	target, home, _ := newTestTarget(t)
	jsonPath, jsoncPath := openCodePath(home, "opencode.json"), openCodePath(home, "opencode.jsonc")
	mustWriteFile(t, jsonPath, `{"model":"a/b"}`)
	jsonc := "{\n  // only comments\n  \"providers\": {}\n}\n"
	mustWriteFile(t, jsoncPath, jsonc)

	status, err := target.Inspect(context.Background(), ports.AgentLocation{Agent: ports.AgentOpenCode})
	if err != nil || status.Path != jsonPath || !status.Exists {
		t.Fatalf("opencode.json must take precedence: %+v %v", status, err)
	}
	_, res := applyOK(t, target, requestForTest(ports.AgentOpenCode, "key-1", "a"), false)
	if res.Path != jsonPath || res.BackupPath != jsonPath+".bak" {
		t.Fatalf("only the written file may be reported/backed up: %+v", res)
	}
	if pathExists(jsoncPath+".bak") || string(mustReadFile(t, jsoncPath)) != jsonc {
		t.Fatal("untouched opencode.jsonc must not be backed up or modified")
	}
}
