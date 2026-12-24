package agentcfg

import (
	"bytes"
	"context"
	"path/filepath"
	"slices"
	"testing"

	"flow-router/internal/domain/catalog"
	"flow-router/internal/ports"
)

func TestJushuDefaultModelPreserved(t *testing.T) {
	deepseekProvider := map[string]any{
		"name": "DeepSeek", "baseUrl": "https://ds.example.test", "apiKey": "user-ds-key",
		"api": "openai-completions", "models": []any{map[string]any{"id": "deepseek-flash"}},
	}
	for _, tc := range []struct {
		name  string
		value any
	}{
		{"external-provider", "deepseek/deepseek-flash"},
		{"flow-manual-pick", "flow/manual-pick"},
		{"non-string-value", 42},
	} {
		t.Run(tc.name, func(t *testing.T) {
			target, home, stateDir := newTestTarget(t)
			fixtureBytes, err := marshalJSONObject(map[string]any{
				"defaultModel": tc.value,
				"theme":        "dark",
				"providers": map[string]any{
					"deepseek": deepseekProvider,
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			fixture := string(fixtureBytes)
			path := filepath.Join(home, ".jushu", "models.json")
			mustWriteFile(t, path, fixture)
			req := requestForTest(ports.AgentJushu, "key-1", "m1", "m2")

			preview, err := target.Plan(context.Background(), req)
			if err != nil {
				t.Fatal(err)
			}
			if len(preview.Conflicts) != 0 || slices.Contains(preview.Conflicts, "defaultModel") ||
				!slices.Contains(preview.Added, "flow") ||
				slices.Contains(preview.Added, "defaultModel") || slices.Contains(preview.Updated, "defaultModel") {
				t.Fatalf("unexpected preview conflicts/diff: %+v", preview)
			}

			_, result := applyOK(t, target, req, false)
			if result.BackupPath != path+".bak" || string(mustReadFile(t, result.BackupPath)) != fixture {
				t.Fatal("backup path or content mismatch")
			}
			merged, err := decodeJSONObject(mustReadFile(t, path), maxConfigBytes)
			if err != nil {
				t.Fatal("merged jushu invalid JSON")
			}
			if !sameJSON(merged["defaultModel"], tc.value) || merged["theme"] != "dark" {
				t.Fatalf("jushu defaultModel or theme changed: %+v", merged)
			}
			providers := merged["providers"].(map[string]any)
			if !sameJSON(providers["deepseek"], deepseekProvider) {
				t.Fatal("deepseek provider was modified")
			}
			flow := providers["flow"].(map[string]any)
			if flow["apiKey"] != testSecret || flow["baseUrl"] != testOrigin+"/v1" {
				t.Fatal("flow provider secret or baseUrl wrong")
			}

			req2 := requestForTest(ports.AgentJushu, "key-1", "m2")
			p2, err := target.Plan(context.Background(), req2)
			if err != nil || len(p2.Conflicts) != 0 {
				t.Fatalf("managed flow update conflicted: %+v %v", p2, err)
			}
			applyOK(t, target, req2, false)
			merged2, _ := decodeJSONObject(mustReadFile(t, path), maxConfigBytes)
			if !sameJSON(merged2["defaultModel"], tc.value) {
				t.Fatal("defaultModel changed on second apply")
			}
			assertTreeHasNoSecret(t, stateDir, testSecret, testSecret2)
		})
	}
}

func TestJushuProviderOwnershipAndExternalEdit(t *testing.T) {
	t.Run("user-flow-provider-conflicts", func(t *testing.T) {
		target, home, _ := newTestTarget(t)
		fixture := `{"defaultModel":"deepseek/deepseek-flash","providers":{"flow":{"name":"Mine","baseUrl":"https://user.example","apiKey":"user-own-key","api":"openai-completions","models":[],"customField":"keep-me"}}}`
		path := filepath.Join(home, ".jushu", "models.json")
		mustWriteFile(t, path, fixture)
		req := requestForTest(ports.AgentJushu, "key-1", "m1")

		preview, err := target.Plan(context.Background(), req)
		if err != nil || !slices.Equal(preview.Conflicts, []string{"flow"}) {
			t.Fatalf("expected only flow provider conflict: %+v %v", preview, err)
		}
		if _, err := target.Apply(context.Background(), req, preview.Revision, false); err == nil {
			t.Fatal("flow conflict applied without allowOverwrite")
		}
		if string(mustReadFile(t, path)) != fixture {
			t.Fatal("rejected apply modified jushu config")
		}
		applyOK(t, target, req, true)
		merged, _ := decodeJSONObject(mustReadFile(t, path), maxConfigBytes)
		flow := merged["providers"].(map[string]any)["flow"].(map[string]any)
		if flow["customField"] != "keep-me" || flow["apiKey"] != testSecret || flow["baseUrl"] != testOrigin+"/v1" {
			t.Fatal("flow overwrite lost unknown field or wrote wrong values")
		}
		if merged["defaultModel"] != "deepseek/deepseek-flash" {
			t.Fatal("defaultModel changed during flow conflict overwrite")
		}
	})

	t.Run("absent-defaultModel-is-not-created", func(t *testing.T) {
		target, home, _ := newTestTarget(t)
		mustWriteFile(t, filepath.Join(home, ".jushu", "models.json"), `{"theme":"dark"}`)
		applyOK(t, target, requestForTest(ports.AgentJushu, "key-1", "m1"), false)
		merged, _ := decodeJSONObject(mustReadFile(t, filepath.Join(home, ".jushu", "models.json")), maxConfigBytes)
		if _, ok := merged["defaultModel"]; ok {
			t.Fatal("absent defaultModel was created")
		}
	})

	t.Run("external-edit-to-managed-flow-becomes-user-owned", func(t *testing.T) {
		target, _, _ := newTestTarget(t)
		_, res := applyOK(t, target, requestForTest(ports.AgentJushu, "key-1", "m1"), false)
		obj, err := decodeJSONObject(mustReadFile(t, res.Path), maxConfigBytes)
		if err != nil {
			t.Fatal(err)
		}
		flow := obj["providers"].(map[string]any)["flow"].(map[string]any)
		flow["humanNote"] = "manual-edit"
		data, err := marshalJSONObject(obj)
		if err != nil {
			t.Fatal(err)
		}
		mustWriteFile(t, res.Path, string(data))

		preview, err := target.Plan(context.Background(), requestForTest(ports.AgentJushu, "key-1", "m2"))
		if err != nil || !slices.Contains(preview.Conflicts, "flow") {
			t.Fatalf("externally edited flow did not conflict: %+v %v", preview, err)
		}
		if _, err := target.Apply(context.Background(), requestForTest(ports.AgentJushu, "key-1", "m2"), preview.Revision, false); err == nil {
			t.Fatal("external flow edit overwritten without allowOverwrite")
		}
	})

	t.Run("defaultModel-within-flow-provider-is-preserved", func(t *testing.T) {
		target, home, _ := newTestTarget(t)
		path := filepath.Join(home, ".jushu", "models.json")
		mustWriteFile(t, path, `{"defaultModel":"flow/manual-pick"}`)
		req := requestForTest(ports.AgentJushu, "key-1", "m1")
		preview, err := target.Plan(context.Background(), req)
		if err != nil || len(preview.Conflicts) != 0 {
			t.Fatalf("flow/* defaultModel treated as conflict: %+v %v", preview, err)
		}
		applyOK(t, target, req, false)
		merged, _ := decodeJSONObject(mustReadFile(t, path), maxConfigBytes)
		if merged["defaultModel"] != "flow/manual-pick" {
			t.Fatal("flow/manual-pick defaultModel was modified")
		}
	})
}

func TestJushuCapabilitiesAndEmptySelectionClear(t *testing.T) {
	target, home, _ := newTestTarget(t)
	cases := []struct {
		id     string
		reason bool
		tool   bool
		vision bool
		want   []any
	}{
		{"cap-all", true, true, true, []any{"thinking", "tool_use", "image_in"}},
		{"cap-reason", true, false, false, []any{"thinking"}},
		{"cap-tool", false, true, false, []any{"tool_use"}},
		{"cap-vision", false, false, true, []any{"image_in"}},
		{"cap-none", false, false, false, []any{}},
	}
	req := requestForTest(ports.AgentJushu, "key-1")
	for _, tc := range cases {
		m := modelForTest(tc.id)
		m.SupportsReasoning, m.SupportsToolCall, m.SupportsVision = tc.reason, tc.tool, tc.vision
		req.Models = append(req.Models, m)
	}
	applyOK(t, target, req, false)
	cfgPath := filepath.Join(home, ".jushu", "models.json")
	obj, err := decodeJSONObject(mustReadFile(t, cfgPath), maxConfigBytes)
	if err != nil {
		t.Fatal(err)
	}
	rawModels := obj["providers"].(map[string]any)["flow"].(map[string]any)["models"].([]any)
	for i, tc := range cases {
		got := rawModels[i].(map[string]any)
		caps, ok := got["capabilities"].([]any)
		if !ok || !slices.Equal(caps, tc.want) {
			t.Fatalf("capabilities case %d mismatch (non-array or wrong values)", i)
		}
	}

	mustWriteFile(t, cfgPath+".extra", "keep")
	obj["defaultModel"] = "deepseek/deepseek-flash"
	withDefault, err := marshalJSONObject(obj)
	if err != nil {
		t.Fatal(err)
	}
	mustWriteFile(t, cfgPath, string(withDefault))
	clearReq := requestForTest(ports.AgentJushu, "key-1")
	clearReq.Models = nil
	preview, err := target.Plan(context.Background(), clearReq)
	if err != nil || len(preview.Conflicts) != 0 || !slices.Contains(preview.Removed, "flow") || slices.Contains(preview.Removed, "defaultModel") {
		t.Fatalf("unexpected clear preview: %+v %v", preview, err)
	}
	applyOK(t, target, clearReq, false)
	rawAfter, _ := decodeJSONObject(mustReadFile(t, cfgPath), maxConfigBytes)
	if rawAfter["defaultModel"] != "deepseek/deepseek-flash" {
		t.Fatal("defaultModel not preserved on clear")
	}
	flowModels, ok := rawAfter["providers"].(map[string]any)["flow"]
	if ok && flowModels != nil {
		t.Fatal("flow provider not removed on clear")
	}

	noop, err := target.Plan(context.Background(), clearReq)
	if err != nil || len(noop.Added)+len(noop.Updated)+len(noop.Removed)+len(noop.Conflicts) != 0 {
		t.Fatalf("clear after clear not empty: %+v %v", noop, err)
	}
	before := mustReadFile(t, cfgPath)
	if _, err := target.Apply(context.Background(), clearReq, noop.Revision, false); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(mustReadFile(t, cfgPath), before) {
		t.Fatal("no-op clear changed config unexpectedly")
	}
}

func TestJushuBaseURLAndSupportEfforts(t *testing.T) {
	t.Run("baseUrl-and-levels-efforts-written", func(t *testing.T) {
		target, home, _ := newTestTarget(t)
		m := modelForTest("m-levels")
		m.ReasoningConfig = map[string]any{
			"levels": []any{
				map[string]any{"key": "low", "label": "Low"},
				map[string]any{"key": "medium", "label": "Medium"},
				map[string]any{"key": "high"},
				map[string]any{"key": "xhigh"},
				map[string]any{"key": "max"},
			},
			"defaultLevel": "high",
		}
		req := requestForTest(ports.AgentJushu, "key-1", "m-fallback")
		req.Models = append([]catalog.Model{m}, req.Models...)
		applyOK(t, target, req, false)

		obj, err := decodeJSONObject(mustReadFile(t, filepath.Join(home, ".jushu", "models.json")), maxConfigBytes)
		if err != nil {
			t.Fatal(err)
		}
		flow := obj["providers"].(map[string]any)["flow"].(map[string]any)
		if flow["baseUrl"] != testOrigin+"/v1" {
			t.Fatalf("flow baseUrl = %v, want %s/v1", flow["baseUrl"], testOrigin)
		}
		models := flow["models"].([]any)
		gotEfforts := models[0].(map[string]any)["supportEfforts"]
		if !sameJSON(gotEfforts, []string{"low", "medium", "high", "xhigh", "max"}) {
			t.Fatalf("levels supportEfforts = %v", gotEfforts)
		}
		fallbackEfforts := models[1].(map[string]any)["supportEfforts"]
		if !sameJSON(fallbackEfforts, []string{"low", "high", "max"}) {
			t.Fatalf("fallback supportEfforts = %v", fallbackEfforts)
		}
	})

	t.Run("jushuSupportEfforts-cases", func(t *testing.T) {
		cases := []struct {
			name string
			cfg  map[string]any
			want []string
		}{
			{"nil-config", nil, []string{"low", "high", "max"}},
			{"no-levels", map[string]any{"defaultLevel": "high"}, []string{"low", "high", "max"}},
			{"empty-levels", map[string]any{"levels": []any{}}, []string{"low", "high", "max"}},
			{"all-empty-or-invalid-keys", map[string]any{"levels": []any{
				map[string]any{"key": ""}, map[string]any{"label": "x"}, "bad", map[string]any{"key": 1},
			}}, []string{"low", "high", "max"}},
			{"skips-empty-preserves-order", map[string]any{"levels": []any{
				map[string]any{"key": "xhigh"}, map[string]any{"key": ""}, map[string]any{"key": "low"},
			}}, []string{"xhigh", "low"}},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				m := modelForTest("m")
				m.ReasoningConfig = tc.cfg
				if got := jushuSupportEfforts(m); !slices.Equal(got, tc.want) {
					t.Fatalf("jushuSupportEfforts = %v, want %v", got, tc.want)
				}
			})
		}
	})
}
