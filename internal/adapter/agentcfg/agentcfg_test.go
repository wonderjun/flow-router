package agentcfg

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"flow-router/internal/domain/catalog"
	"flow-router/internal/ports"
)

const (
	testOrigin  = "https://gateway.example.test"
	testSecret  = "sk-vault-test-plain-7c9a2b4d6e8f0011"
	testSecret2 = "sk-vault-test-plain-ffeeddccbbaa9988"
)

func newTestTarget(t *testing.T) (*Target, string, string) {
	t.Helper()
	base := t.TempDir()
	home := filepath.Join(base, "agent-home")
	stateDir := filepath.Join(base, "appdata")
	return New(
		func() (string, error) { return home, nil },
		testOrigin,
		func() (string, error) { return stateDir, nil },
	), home, stateDir
}

func modelForTest(id string) catalog.Model {
	return catalog.Model{
		ModelKey: id, ModelName: "Model " + id,
		ContextWindow: 200000, MaxOutputTokens: 64000,
		SupportsReasoning: true, SupportsToolCall: true, SupportsVision: true,
	}
}

func requestForTest(agent ports.AgentKind, keyID string, ids ...string) ports.AgentSyncRequest {
	models := make([]catalog.Model, 0, len(ids))
	for _, id := range ids {
		models = append(models, modelForTest(id))
	}
	return ports.AgentSyncRequest{
		Location: ports.AgentLocation{UserID: "user-1", Agent: agent},
		KeyID:    keyID, APIKey: testSecret, Models: models,
	}
}

func applyOK(t *testing.T, target *Target, req ports.AgentSyncRequest, allow bool) (ports.AgentPreview, ports.AgentSyncResult) {
	t.Helper()
	preview, err := target.Plan(context.Background(), req)
	if err != nil {
		t.Fatalf("Plan failed: %v", err)
	}
	result, err := target.Apply(context.Background(), req, preview.Revision, allow)
	if err != nil {
		t.Fatalf("Apply failed: %v", err)
	}
	return preview, result
}

func mustWriteFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func mustReadFile(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read failed for %s: %v", path, err)
	}
	return data
}

func pathExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func stateFilePath(stateDir string, agent ports.AgentKind) string {
	return filepath.Join(stateDir, "agentcfg", string(agent), "state.json")
}

func assertTreeHasNoSecret(t *testing.T, root string, secrets ...string) {
	t.Helper()
	if !pathExists(root) {
		return
	}
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		for _, secret := range secrets {
			if secret != "" && bytes.Contains(data, []byte(secret)) {
				t.Fatalf("plaintext leaked into non-config file %s", path)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func assertPreviewSafe(t *testing.T, preview ports.AgentPreview, secret string) {
	t.Helper()
	// 契约例外：Files[].Content 为将写入文件原文，允许含 apiKey 明文；摘要字段仍不得含明文。
	summary := preview
	summary.Files = nil
	data, err := json.Marshal(summary)
	if err != nil || strings.Contains(string(data), secret) {
		t.Fatal("preview summary contains secret or failed to encode")
	}
}

func allAgents() []ports.AgentKind {
	return []ports.AgentKind{ports.AgentJushu, ports.AgentWorkbuddy, ports.AgentCodex, ports.AgentOpenCode, ports.AgentQoder, ports.AgentZCode, ports.AgentKimiCode, ports.AgentMinimaxCode}
}

// TestInspectAndPlanAreReadOnlyWithGlobalPaths：每个 Agent 的 live 目标路径与只读性。
func TestInspectAndPlanAreReadOnlyWithGlobalPaths(t *testing.T) {
	cases := map[ports.AgentKind]string{
		ports.AgentJushu:       filepath.Join(".jushu", "models.json"),
		ports.AgentWorkbuddy:   filepath.Join(".workbuddy", "models.json"),
		ports.AgentCodex:       filepath.Join(".codex", "config.toml"),
		ports.AgentOpenCode:    filepath.Join(".config", "opencode", "opencode.json"),
		ports.AgentQoder:       filepath.Join(".qoder", "settings.json"),
		ports.AgentZCode:       filepath.Join(".zcode", "v2", "provider_config.json"),
		ports.AgentKimiCode:    filepath.Join(".kimi-code", "config.toml"),
		ports.AgentMinimaxCode: filepath.Join(".minimax", "config.yaml"),
	}
	for agent, rel := range cases {
		t.Run(string(agent), func(t *testing.T) {
			target, home, stateDir := newTestTarget(t)
			req := requestForTest(agent, "key-1", "m-a", "m-b")
			ctx := context.Background()
			status, err := target.Inspect(ctx, req.Location)
			if err != nil {
				t.Fatal(err)
			}
			wantPath := filepath.Join(home, rel)
			if status.Path != wantPath || status.Exists {
				t.Fatalf("unexpected inspect status: %+v", status)
			}
			p1, err := target.Plan(ctx, req)
			if err != nil {
				t.Fatal(err)
			}
			p2, err := target.Plan(ctx, req)
			if err != nil || p1.Revision == "" || p1.Revision != p2.Revision {
				t.Fatalf("revision not reproducible: %+v / %+v err=%v", p1, p2, err)
			}
			if p1.Path != wantPath {
				t.Fatalf("preview path = %q, want %q", p1.Path, wantPath)
			}
			assertPreviewSafe(t, p1, testSecret)
			if pathExists(home) || pathExists(stateDir) {
				t.Fatal("read-only operation created directories")
			}
		})
	}
}

func TestFreshCreateFormatsPermissionsAndState(t *testing.T) {
	for _, agent := range allAgents() {
		t.Run(string(agent), func(t *testing.T) {
			target, home, stateDir := newTestTarget(t)
			mA := modelForTest("m-a")
			mB := modelForTest("m-b")
			mB.SupportsReasoning, mB.SupportsToolCall, mB.SupportsVision = false, true, false
			mB.ContextWindow, mB.MaxOutputTokens = 32000, 4096
			req := requestForTest(agent, "key-1", "m-a", "m-b")
			req.Models = []catalog.Model{mA, mB}

			preview, result := applyOK(t, target, req, false)
			if result.BackupPath != "" || result.Added == 0 || preview.Path != result.Path {
				t.Fatalf("unexpected first result: %+v", result)
			}
			status, err := target.Inspect(context.Background(), req.Location)
			if err != nil || !status.Exists || status.Path != result.Path {
				t.Fatalf("inspect after create = %+v, %v", status, err)
			}

			cfgBytes := mustReadFile(t, result.Path)
			switch agent {
			case ports.AgentJushu:
				obj, err := decodeJSONObject(cfgBytes, maxConfigBytes)
				if err != nil {
					t.Fatal("jushu config is not valid JSON")
				}
				if _, ok := obj["defaultModel"]; ok {
					t.Fatal("jushu defaultModel written unexpectedly")
				}
				providers := obj["providers"].(map[string]any)
				if len(providers) != 1 {
					t.Fatal("unexpected jushu providers")
				}
				flow := providers["flow"].(map[string]any)
				if flow["baseUrl"] != testOrigin+"/v1" || flow["api"] != "openai-completions" {
					t.Fatal("jushu provider baseUrl/api mismatch")
				}
				if flow["apiKey"] != testSecret {
					t.Fatal("jushu apiKey not written from request")
				}
				models := flow["models"].([]any)
				if len(models) != 2 {
					t.Fatal("jushu models count mismatch")
				}
				m0 := models[0].(map[string]any)
				caps0 := m0["capabilities"].([]any)
				if !slices.Equal(caps0, []any{"thinking", "tool_use", "image_in"}) {
					t.Fatal("jushu m-a capabilities mismatch")
				}
				if !sameJSON(m0["supportEfforts"], []string{"low", "high", "max"}) || m0["contextWindow"].(json.Number).String() != "200000" {
					t.Fatal("jushu m-a limits or efforts mismatch")
				}
				m1 := models[1].(map[string]any)
				if !sameJSON(m1["capabilities"], []string{"tool_use"}) {
					t.Fatal("jushu m-b capabilities mismatch")
				}
			case ports.AgentWorkbuddy:
				doc, err := parseWorkbuddyDocument(cfgBytes, true)
				if err != nil || len(doc.models) != 2 {
					t.Fatal("workbuddy parse failed")
				}
				first := doc.models[0]
				if first["vendor"] != "OpenAI" || first["url"] != testOrigin+"/v1/chat/completions" || first["apiKey"] != testSecret {
					t.Fatal("workbuddy model provider fields mismatch")
				}
				if first["maxInputTokens"].(json.Number).String() != "200000" || first["supportsToolCall"] != true {
					t.Fatal("workbuddy model limits mismatch")
				}
				if doc.hasAvailableModels {
					t.Fatal("absent availableModels must remain absent")
				}
			case ports.AgentOpenCode:
				root := parseOpenCodeOutput(t, cfgBytes)
				flow := openCodeFlow(t, root)
				if flow["settings"].(map[string]any)["apiKey"] != testSecret {
					t.Fatal("opencode apiKey not written from request")
				}
				models := flow["models"].(map[string]any)
				if len(models) != 2 {
					t.Fatal("opencode models count mismatch")
				}
				limit := models["m-b"].(map[string]any)["limit"].(map[string]any)
				if limit["context"].(json.Number).String() != "32000" || limit["output"].(json.Number).String() != "4096" {
					t.Fatal("opencode m-b limits mismatch")
				}
			case ports.AgentQoder:
				root := parseQoderOutput(t, cfgBytes)
				flow := qoderFlow(t, root)
				if flow["apiKey"] != testSecret || flow["protocol"] != "openai" || len(flow["models"].([]any)) != 2 {
					t.Fatal("qoder provider or models mismatch")
				}
			case ports.AgentZCode:
				root := parseZCodeOutput(t, cfgBytes)
				cfg := root["config"].(map[string]any)
				rules := cfg["providerConfigRules"].(map[string]any)["providerRules"].([]any)
				if root["schemaVersion"].(interface{ String() string }).String() != "1" || len(rules) != 1 || rules[0].(map[string]any)["providerId"] != "flow" {
					t.Fatal("zcode provider rule mismatch")
				}
				if len(cfg["modelConfigRules"].(map[string]any)["providerModelRules"].([]any)) != 2 {
					t.Fatal("zcode model rules count mismatch")
				}
			case ports.AgentKimiCode:
				if !slices.Equal(kimiBlockBodiesByName(t, cfgBytes, "providers", "flow"), []string{`type = "openai"`, `base_url = "` + testOrigin + `/v1"`, `api_key = "` + testSecret + `"`}) ||
					len(kimiBlockBodiesByName(t, cfgBytes, "models", "flow/m-a")) != 8 || len(kimiBlockBodiesByName(t, cfgBytes, "models", "flow/m-b")) != 6 {
					t.Fatal("kimi blocks mismatch")
				}
			case ports.AgentMinimaxCode:
				root := minimaxParse(t, cfgBytes)
				flow := minimaxFlow(t, root)
				if flow["options"].(map[string]any)["apiKey"] != testSecret || len(flow["models"].(map[string]any)) != 2 {
					t.Fatal("minimax provider or models mismatch")
				}
			case ports.AgentCodex:
				cfg := string(cfgBytes)
				for _, want := range []string{
					`model = "m-a"`, `model_provider = "flow"`, `[model_providers.flow]`,
					`name = "Flow Router"`, `base_url = "` + testOrigin + `/v1"`, `wire_api = "chat"`,
					`env_key = "OPENAI_API_KEY"`, `requires_openai_auth = false`,
				} {
					if !strings.Contains(cfg, want) {
						t.Fatalf("codex config missing line %q", want)
					}
				}
				if strings.Contains(cfg, `"m-b"`) || strings.Contains(cfg, testSecret) {
					t.Fatal("codex config.toml has wrong model count or secret")
				}
				authBytes := mustReadFile(t, filepath.Join(home, ".codex", "auth.json"))
				auth, err := decodeJSONObject(authBytes, maxConfigBytes)
				if err != nil || auth["OPENAI_API_KEY"] != testSecret || len(auth) != 1 {
					t.Fatal("codex auth.json mismatch")
				}
				if pathExists(filepath.Join(home, ".codex", "auth.json.bak")) {
					t.Fatal("auth backup must not exist on first create")
				}
			}

			permTarget := result.Path
			if info, err := os.Stat(permTarget); err != nil || info.Mode().Perm() != 0o600 {
				t.Fatalf("config file mode = %v, %v", info, err)
			}
			if info, err := os.Stat(filepath.Dir(permTarget)); err != nil || info.Mode().Perm() != 0o700 {
				t.Fatalf("config dir mode = %v, %v", info, err)
			}
			sp := stateFilePath(stateDir, agent)
			if info, err := os.Stat(sp); err != nil || info.Mode().Perm() != 0o600 {
				t.Fatalf("state file mode = %v, %v", info, err)
			}
			assertTreeHasNoSecret(t, stateDir, testSecret, testSecret2)
		})
	}
}

func TestRevisionCoversSecretKindAndFiles(t *testing.T) {
	snap := targetSnapshot{
		files:      map[string]targetFile{"models.json": {Data: []byte(`{"models":[]}`), Exists: true}},
		targetHash: hashString("t"), stateBytes: []byte(`{"version":1,"units":{}}`), stateExists: true,
	}
	baseReq := requestForTest(ports.AgentJushu, "key-1", "m-a")
	baseRev := previewRevision(testOrigin, "/tmp/models.json", baseReq, snap)
	changedSecret := baseReq
	changedSecret.APIKey = testSecret2
	changedKind := baseReq
	changedKind.Location.Agent = ports.AgentWorkbuddy
	if previewRevision(testOrigin, "/tmp/models.json", changedSecret, snap) == baseRev ||
		previewRevision(testOrigin, "/tmp/models.json", changedKind, snap) == baseRev {
		t.Fatal("revision failed to bind secret or agent kind")
	}

	for _, agent := range allAgents() {
		t.Run(string(agent), func(t *testing.T) {
			target, _, stateDir := newTestTarget(t)
			req := requestForTest(agent, "key-1", "m-a")
			preview, err := target.Plan(context.Background(), req)
			if err != nil {
				t.Fatal(err)
			}

			badSecret := req
			badSecret.APIKey = testSecret2
			badKey := req
			badKey.KeyID = "key-2"
			badModels := req
			badModels.Models = []catalog.Model{modelForTest("m-other")}
			badAgent := req
			badAgent.Location.Agent = ports.AgentWorkbuddy
			if agent == ports.AgentWorkbuddy {
				badAgent.Location.Agent = ports.AgentJushu
			}
			for name, bad := range map[string]ports.AgentSyncRequest{
				"secret": badSecret, "key": badKey, "models": badModels, "agent": badAgent,
			} {
				if _, err := target.Apply(context.Background(), bad, preview.Revision, true); !errors.Is(err, ports.ErrAgentConfigChanged) {
					t.Fatalf("%s change accepted with old revision: %v", name, err)
				}
			}

			_, first := applyOK(t, target, req, false)
			beforeCfg := mustReadFile(t, first.Path)
			p2, err := target.Plan(context.Background(), req)
			if err != nil {
				t.Fatal(err)
			}
			external := string(beforeCfg) + "\n"
			if agent == ports.AgentCodex {
				external = strings.Replace(string(beforeCfg), `model = "m-a"`, `model = "external-model"`, 1)
			} else if agent == ports.AgentWorkbuddy {
				external = `{"models":[],"external":true}` + "\n"
			}
			mustWriteFile(t, first.Path, external)
			if _, err := target.Apply(context.Background(), req, p2.Revision, true); !errors.Is(err, ports.ErrAgentConfigChanged) {
				t.Fatalf("external config edit accepted: %v", err)
			}
			if string(mustReadFile(t, first.Path)) != external {
				t.Fatal("stale apply overwrote external edit")
			}

			mustWriteFile(t, first.Path, string(beforeCfg))
			p3, err := target.Plan(context.Background(), req)
			if err != nil {
				t.Fatal(err)
			}
			statePath := stateFilePath(stateDir, agent)
			mustWriteFile(t, statePath, string(mustReadFile(t, statePath))+"\n")
			if _, err := target.Apply(context.Background(), req, p3.Revision, true); !errors.Is(err, ports.ErrAgentConfigChanged) {
				t.Fatalf("state edit accepted: %v", err)
			}

			if agent == ports.AgentCodex {
				mustWriteFile(t, statePath, strings.TrimSpace(string(mustReadFile(t, statePath))))
				p4, err := target.Plan(context.Background(), req)
				if err != nil {
					t.Fatal(err)
				}
				authPath := filepath.Join(filepath.Dir(first.Path), "auth.json")
				authBefore := mustReadFile(t, authPath)
				mustWriteFile(t, authPath, strings.Replace(string(authBefore), testSecret, testSecret2, 1))
				if _, err := target.Apply(context.Background(), req, p4.Revision, true); !errors.Is(err, ports.ErrAgentConfigChanged) {
					t.Fatalf("auth.json external edit accepted: %v", err)
				}
				if !bytes.Equal(mustReadFile(t, authPath), mustReadFileAfterEdit(authBefore, testSecret, testSecret2)) {
					t.Fatal("stale apply overwrote external auth edit")
				}
			}
		})
	}
}

func mustReadFileAfterEdit(before []byte, from, to string) []byte {
	return []byte(strings.Replace(string(before), from, to, 1))
}

func TestBackupExactBytesAndManagedUpdateWithoutConflict(t *testing.T) {
	for _, agent := range allAgents() {
		t.Run(string(agent), func(t *testing.T) {
			target, home, stateDir := newTestTarget(t)
			rel := map[ports.AgentKind]string{
				ports.AgentJushu:       filepath.Join(".jushu", "models.json"),
				ports.AgentWorkbuddy:   filepath.Join(".workbuddy", "models.json"),
				ports.AgentCodex:       filepath.Join(".codex", "config.toml"),
				ports.AgentOpenCode:    filepath.Join(".config", "opencode", "opencode.json"),
				ports.AgentQoder:       filepath.Join(".qoder", "settings.json"),
				ports.AgentZCode:       filepath.Join(".zcode", "v2", "provider_config.json"),
				ports.AgentKimiCode:    filepath.Join(".kimi-code", "config.toml"),
				ports.AgentMinimaxCode: filepath.Join(".minimax", "config.yaml"),
			}[agent]
			original := map[ports.AgentKind]string{
				ports.AgentJushu:       `{"providers":{"other":{"name":"other"}}}`,
				ports.AgentWorkbuddy:   `{"models":[{"id":"user-keep","name":"Keep","vendor":"Other"}]}`,
				ports.AgentOpenCode:    `{"providers":{"other":{"name":"other"}}}`,
				ports.AgentQoder:       `{"providers":{"other":{"name":"other"}}}`,
				ports.AgentZCode:       `{"schemaVersion":1,"config":{"providerConfigRules":{"providerRules":[{"providerId":"other","enabled":true,"config":{"api":{"type":"openai-chat-completions","baseUrl":"https://x"}}}]}}}`,
				ports.AgentKimiCode:    "[providers.other]\ntype = \"openai\"\n",
				ports.AgentMinimaxCode: "defaultModel: other\ncustom_provider:\n  other:\n    name: other\n",
			}[agent]
			if agent != ports.AgentCodex {
				mustWriteFile(t, filepath.Join(home, rel), original)
			}

			req := requestForTest(agent, "key-1", "m-a")
			_, first := applyOK(t, target, req, true)
			beforeSecond := mustReadFile(t, first.Path)

			req2 := requestForTest(agent, "key-1", "m-b")
			req2.APIKey = testSecret2
			preview, err := target.Plan(context.Background(), req2)
			if err != nil {
				t.Fatal(err)
			}
			if len(preview.Conflicts) != 0 {
				t.Fatalf("managed update produced conflicts: %+v", preview.Conflicts)
			}
			_, second := applyOK(t, target, req2, false)
			if second.BackupPath == "" || !bytes.Equal(mustReadFile(t, second.BackupPath), beforeSecond) {
				t.Fatal("backup is not exact previous config bytes")
			}
			assertTreeHasNoSecret(t, stateDir, testSecret, testSecret2)
		})
	}
}

func TestStateIsolatedPerAgentInStateDir(t *testing.T) {
	target, home, stateDir := newTestTarget(t)
	results := make(map[ports.AgentKind]string)
	for _, agent := range allAgents() {
		_, res := applyOK(t, target, requestForTest(agent, "key-1", "m-a"), false)
		results[agent] = res.Path
		sp := stateFilePath(stateDir, agent)
		if !pathExists(sp) {
			t.Fatalf("missing per-agent state for %s", agent)
		}
	}
	if len(map[string]bool{results[ports.AgentJushu]: true, results[ports.AgentWorkbuddy]: true, results[ports.AgentCodex]: true}) != 3 {
		t.Fatal("agent target paths are not distinct")
	}
	for _, p := range results {
		if !strings.HasPrefix(p, home+string(filepath.Separator)) {
			t.Fatal("target escaped home directory")
		}
	}
	jushuState := mustReadFile(t, stateFilePath(stateDir, ports.AgentJushu))
	jushuCfgBefore := mustReadFile(t, results[ports.AgentJushu])

	applyOK(t, target, requestForTest(ports.AgentWorkbuddy, "key-2", "m-z"), false)
	if !bytes.Equal(mustReadFile(t, stateFilePath(stateDir, ports.AgentJushu)), jushuState) ||
		!bytes.Equal(mustReadFile(t, results[ports.AgentJushu]), jushuCfgBefore) {
		t.Fatal("workbuddy apply modified jushu config or state")
	}
	assertTreeHasNoSecret(t, stateDir, testSecret)
}

func TestSymlinksRejectedWithoutTouchingOutsideFiles(t *testing.T) {
	for _, agent := range allAgents() {
		relDir := map[ports.AgentKind]string{ports.AgentJushu: ".jushu", ports.AgentWorkbuddy: ".workbuddy", ports.AgentCodex: ".codex", ports.AgentOpenCode: filepath.Join(".config", "opencode"), ports.AgentQoder: ".qoder", ports.AgentZCode: filepath.Join(".zcode", "v2"), ports.AgentKimiCode: ".kimi-code", ports.AgentMinimaxCode: ".minimax"}[agent]
		primary := map[ports.AgentKind]string{ports.AgentJushu: "models.json", ports.AgentWorkbuddy: "models.json", ports.AgentCodex: "config.toml", ports.AgentOpenCode: "opencode.json", ports.AgentQoder: "settings.json", ports.AgentZCode: "provider_config.json", ports.AgentKimiCode: "config.toml", ports.AgentMinimaxCode: "config.yaml"}[agent]

		t.Run(string(agent)+"-dir-symlink", func(t *testing.T) {
			target, home, _ := newTestTarget(t)
			outside := t.TempDir()
			mustWriteFile(t, filepath.Join(outside, "sentinel"), "keep-safe")
			if err := os.MkdirAll(filepath.Dir(filepath.Join(home, relDir)), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(outside, filepath.Join(home, relDir)); err != nil {
				t.Fatal(err)
			}
			req := requestForTest(agent, "key-1", "a")
			if _, err := target.Plan(context.Background(), req); err == nil {
				t.Fatal("symlink target dir accepted by Plan")
			}
			if _, err := target.Apply(context.Background(), req, "any", true); err == nil {
				t.Fatal("symlink target dir accepted by Apply")
			}
			if string(mustReadFile(t, filepath.Join(outside, "sentinel"))) != "keep-safe" {
				t.Fatal("outside symlink target modified")
			}
		})

		t.Run(string(agent)+"-config-symlink", func(t *testing.T) {
			target, home, _ := newTestTarget(t)
			outside := t.TempDir()
			sentinel := filepath.Join(outside, "sentinel.json")
			mustWriteFile(t, sentinel, `{"models":[]}`)
			mustWriteFile(t, filepath.Join(home, relDir, primary), "placeholder")
			cfgPath := filepath.Join(home, relDir, primary)
			if err := os.Remove(cfgPath); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(sentinel, cfgPath); err != nil {
				t.Fatal(err)
			}
			req := requestForTest(agent, "key-1", "a")
			if _, err := target.Plan(context.Background(), req); err == nil {
				t.Fatal("config symlink accepted")
			}
			if string(mustReadFile(t, sentinel)) != `{"models":[]}` {
				t.Fatal("symlink config target modified")
			}
		})

		t.Run(string(agent)+"-state-and-backup-symlink", func(t *testing.T) {
			target, _, stateDir := newTestTarget(t)
			req := requestForTest(agent, "key-1", "a")
			_, first := applyOK(t, target, req, false)

			statePath := stateFilePath(stateDir, agent)
			outside := t.TempDir()
			sentinel := filepath.Join(outside, "sentinel")
			mustWriteFile(t, sentinel, "outside-sentinel")
			if err := os.Remove(statePath); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(sentinel, statePath); err != nil {
				t.Fatal(err)
			}
			if _, err := target.Plan(context.Background(), requestForTest(agent, "key-1", "b")); err == nil {
				t.Fatal("state symlink accepted by Plan")
			}
			if string(mustReadFile(t, sentinel)) != "outside-sentinel" {
				t.Fatal("state symlink target modified")
			}
			if err := os.Remove(statePath); err != nil {
				t.Fatal(err)
			}

			bakPath := filepath.Join(filepath.Dir(first.Path), primary+".bak")
			if err := os.Symlink(sentinel, bakPath); err != nil {
				t.Fatal(err)
			}
			beforeCfg := mustReadFile(t, first.Path)
			preview, err := target.Plan(context.Background(), requestForTest(agent, "key-1", "b"))
			if err != nil {
				t.Fatal("Plan should not need to read backup path")
			}
			reqB := requestForTest(agent, "key-1", "b")
			if _, err := target.Apply(context.Background(), reqB, preview.Revision, true); err == nil {
				t.Fatal("backup symlink accepted by Apply")
			}
			if string(mustReadFile(t, sentinel)) != "outside-sentinel" || !bytes.Equal(mustReadFile(t, first.Path), beforeCfg) {
				t.Fatal("symlink backup caused external or config modification")
			}
		})
	}
}

func TestStateTransitionFailuresAndCancellation(t *testing.T) {
	for _, agent := range allAgents() {
		for _, failCall := range []int{1, 2} {
			t.Run(string(agent)+"-state-fail-"+string(rune('0'+failCall)), func(t *testing.T) {
				target, _, _ := newTestTarget(t)
				reqA := requestForTest(agent, "key-1", "a")
				_, first := applyOK(t, target, reqA, false)
				before := mustReadFile(t, first.Path)

				calls := 0
				target.writeState = func(root *os.Root, name string, data []byte) error {
					calls++
					if calls == failCall {
						return errors.New("injected state write failure")
					}
					return atomicWriteFile(context.Background(), root, name, data)
				}
				reqB := requestForTest(agent, "key-1", "b")
				preview, err := target.Plan(context.Background(), reqB)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := target.Apply(context.Background(), reqB, preview.Revision, false); err == nil {
					t.Fatal("injected state failure was hidden")
				}
				afterFailure := mustReadFile(t, first.Path)
				if failCall == 1 && !bytes.Equal(afterFailure, before) {
					t.Fatal("config modified when transitional state write failed")
				}
				if failCall == 2 && bytes.Equal(afterFailure, before) {
					t.Fatal("config not written when committed state write failed")
				}

				target.writeState = nil
				recovery, err := target.Plan(context.Background(), reqB)
				if err != nil {
					t.Fatalf("recovery Plan failed: %v", err)
				}
				if len(recovery.Conflicts) != 0 {
					t.Fatalf("ownership weakened after state failure: %+v", recovery.Conflicts)
				}
				if _, err := target.Apply(context.Background(), reqB, recovery.Revision, false); err != nil {
					t.Fatalf("recovery Apply failed: %v", err)
				}
			})
		}

		t.Run(string(agent)+"-cancel-phases", func(t *testing.T) {
			target, home, _ := newTestTarget(t)
			req := requestForTest(agent, "key-1", "a")
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			if _, err := target.Inspect(ctx, req.Location); !errors.Is(err, context.Canceled) {
				t.Fatalf("Inspect ignored cancel: %v", err)
			}
			if _, err := target.Plan(ctx, req); !errors.Is(err, context.Canceled) {
				t.Fatalf("Plan ignored cancel: %v", err)
			}
			if pathExists(home) {
				t.Fatal("canceled calls created home")
			}

			ctx2, cancel2 := context.WithCancel(context.Background())
			target.writeState = func(root *os.Root, name string, data []byte) error {
				if err := atomicWriteFile(ctx2, root, name, data); err != nil {
					return err
				}
				cancel2()
				return nil
			}
			preview, err := target.Plan(context.Background(), req)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := target.Apply(ctx2, req, preview.Revision, false); err == nil {
				t.Fatal("cancel after transitional state reported success")
			}
			target.writeState = nil
			status, err := target.Inspect(context.Background(), req.Location)
			if err != nil || status.Exists {
				t.Fatalf("canceled transitional apply wrote config: %+v %v", status, err)
			}

			ctx3, cancel3 := context.WithCancel(context.Background())
			defer cancel3()
			calls := 0
			target.writeState = func(root *os.Root, name string, data []byte) error {
				if err := atomicWriteFile(context.Background(), root, name, data); err != nil {
					return err
				}
				calls++
				if calls == 2 {
					cancel3()
				}
				return nil
			}
			preview, err = target.Plan(context.Background(), req)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := target.Apply(ctx3, req, preview.Revision, false); err != nil {
				t.Fatalf("committed Apply reported failure after post-commit cancel: %v", err)
			}
		})
	}
}

func TestMalformedAndAmbiguousInputsRejected(t *testing.T) {
	cases := map[ports.AgentKind][]string{
		ports.AgentJushu: {
			`{"providers":{},"providers":{}}`, `{"Providers":{}}`,
			`{"providers":{"flow":[]}}`, `{"providers":{"flow":{"baseUrl":"a","baseUrl":"b"}}}`,
		},
		ports.AgentWorkbuddy: {
			`{"models":[{"id":"a"},{"id":"a"}]}`, `{"models":[{"id":"a","ID":"b"}]}`,
			`{"Models":[]}`, `{"models":[],"availableModels":null}`,
			`[1]`, `[{"id":"a","Reasoning":{}}]`,
		},
	}
	for agent, fixtures := range cases {
		for _, fixture := range fixtures {
			target, home, _ := newTestTarget(t)
			relDir := ".jushu"
			if agent == ports.AgentWorkbuddy {
				relDir = ".workbuddy"
			}
			path := filepath.Join(home, relDir, "models.json")
			mustWriteFile(t, path, fixture)
			req := requestForTest(agent, "key-1", "a")
			if _, err := target.Plan(context.Background(), req); err == nil {
				t.Fatalf("malformed config accepted for %s", agent)
			}
			if string(mustReadFile(t, path)) != fixture {
				t.Fatal("malformed config modified")
			}
		}
	}

	t.Run("codex-ambiguous-toml-and-auth", func(t *testing.T) {
		for _, src := range []string{
			"model = \"a\"\nmodel = \"b\"\n",
			"[model_providers.flow]\nname = \"x\"\n[model_providers.flow]\nname = \"y\"\n",
		} {
			target, home, _ := newTestTarget(t)
			mustWriteFile(t, filepath.Join(home, ".codex", "config.toml"), src)
			if _, err := target.Plan(context.Background(), requestForTest(ports.AgentCodex, "key-1", "a")); err == nil {
				t.Fatal("ambiguous TOML accepted")
			}
		}
		target, home, _ := newTestTarget(t)
		mustWriteFile(t, filepath.Join(home, ".codex", "auth.json"), `{"OPENAI_API_KEY":"x","OPENAI_API_KEY":"y"}`)
		if _, err := target.Plan(context.Background(), requestForTest(ports.AgentCodex, "key-1", "a")); err == nil {
			t.Fatal("duplicate auth JSON key accepted")
		}
	})

	t.Run("empty-secret-and-invalid-kind", func(t *testing.T) {
		target, _, _ := newTestTarget(t)
		req := requestForTest(ports.AgentJushu, "key-1", "a")
		req.APIKey = ""
		if _, err := target.Plan(context.Background(), req); err == nil {
			t.Fatal("empty secret accepted")
		}
		badLoc := ports.AgentLocation{UserID: "u", Agent: "other"}
		if _, err := target.Inspect(context.Background(), badLoc); err == nil {
			t.Fatal("unknown agent kind accepted by Inspect")
		}
	})
}

// TestCleanupWithEmptyAPIKeyOnlyRemovesManagedUnits 锁定关闭开关的契约：
// APIKey=="" + Models==nil 的显式清理在 Plan/Apply 中只产生删除——不渲染
// provider、不写空 apiKey、不触碰 codex auth.json 的 OPENAI_API_KEY。
// 带模型的写入仍拒绝空明文。
func TestCleanupWithEmptyAPIKeyOnlyRemovesManagedUnits(t *testing.T) {
	ctx := context.Background()
	for _, agent := range ports.AgentOrder {
		t.Run(string(agent), func(t *testing.T) {
			target, home, _ := newTestTarget(t)
			writeReq := requestForTest(agent, "key-1", "chat-g1", "chat-both")
			applyOK(t, target, writeReq, false)

			offReq := ports.AgentSyncRequest{
				Location: writeReq.Location, KeyID: "key-1", APIKey: "", Models: nil,
			}
			preview, err := target.Plan(ctx, offReq)
			if err != nil {
				t.Fatalf("cleanup Plan must not reject empty APIKey: %v", err)
			}
			if len(preview.Added) != 0 || len(preview.Updated) != 0 {
				t.Fatalf("cleanup preview must only contain removals: added=%v updated=%v removed=%v",
					preview.Added, preview.Updated, preview.Removed)
			}
			if len(preview.Conflicts) != 0 {
				t.Fatalf("cleanup must never conflict (unmanaged entries stay): %v", preview.Conflicts)
			}
			if len(preview.Removed) == 0 && preview.Revision != "" {
				t.Fatalf("cleanup after a full managed write must remove owned units: %+v", preview)
			}
			result, err := target.Apply(ctx, offReq, preview.Revision, false)
			if err != nil {
				t.Fatalf("cleanup Apply failed: %v", err)
			}
			if result.Added != 0 || result.Updated != 0 {
				t.Fatalf("cleanup Apply must not write entries: %+v", result)
			}
			// 落盘文件不得出现空明文写入；config 里原有的明文只能是被保留的
			// 非托管内容，本测试只有托管写入，清理后一律不应再出现密钥字段。
			err = filepath.WalkDir(home, func(path string, d fs.DirEntry, err error) error {
				if err != nil || d.IsDir() {
					return err
				}
				data, err := os.ReadFile(path)
				if err != nil {
					return err
				}
				text := string(data)
				for _, empty := range []string{`"apiKey": ""`, `"apiKey":""`, `api_key = ""`, "apiKey: ''", `apiKey: ""`} {
					if strings.Contains(text, empty) {
						t.Fatalf("cleanup wrote empty apiKey into %s", path)
					}
				}
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
		})
	}

	// 带模型写入仍拒绝空明文（防止放宽后的回归）。
	t.Run("write still requires plaintext", func(t *testing.T) {
		target, _, _ := newTestTarget(t)
		req := requestForTest(ports.AgentJushu, "key-1", "chat-g1")
		req.APIKey = ""
		if _, err := target.Plan(ctx, req); err == nil {
			t.Fatal("Plan with models but empty APIKey must be rejected")
		}
	})

	// codex auth.json 在清理时逐字节保留（含既有 OPENAI_API_KEY 与 OAuth 字段）。
	t.Run("codex auth preserved byte for byte", func(t *testing.T) {
		target, home, _ := newTestTarget(t)
		writeReq := requestForTest(ports.AgentCodex, "key-1", "chat-g1")
		applyOK(t, target, writeReq, false)
		authPath := filepath.Join(home, ".codex", "auth.json")
		before := mustReadFile(t, authPath)

		offReq := ports.AgentSyncRequest{Location: writeReq.Location, KeyID: "key-1", APIKey: "", Models: nil}
		preview, err := target.Plan(ctx, offReq)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := target.Apply(ctx, offReq, preview.Revision, false); err != nil {
			t.Fatal(err)
		}
		after := mustReadFile(t, authPath)
		if string(before) != string(after) {
			t.Fatalf("cleanup must not touch auth.json:\nbefore=%s\nafter=%s", before, after)
		}
		if !strings.Contains(string(after), testSecret) {
			t.Fatal("managed OPENAI_API_KEY must survive cleanup (auth is intentionally preserved)")
		}
	})
}
