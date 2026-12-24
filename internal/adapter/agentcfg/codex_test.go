package agentcfg

import (
	"bytes"
	"context"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"flow-router/internal/ports"
)

const codexAuthFixture = `{
  "auth_mode": "chatgpt",
  "last_refresh": "2026-12-01T10:00:00Z",
  "tokens": {
    "id_token": "oauth-id-token-value",
    "access_token": "oauth-access-token-value",
    "refresh_token": "oauth-refresh-token-value",
    "account_id": "acct-123"
  },
  "custom_user_field": {"keep": [1, 2, 3]}
}
`

func TestCodexTextMergeByteForByteGolden(t *testing.T) {
	srcLF := `# user config header
model = "devin/swe-2-1" # inline user comment on model
openai_base_url = "http://127.0.0.1:15721/v1"
model_catalog_json = "/Users/demo/.codex/custom-catalog.json"
# model = "commented-model-must-stay"

instructions = """
line one
model = "inside-multiline-must-stay"
[model_providers.flow]
"""

[plugins.browser]
enabled = true

[mcp_servers.files]
command = "npx"
args = ["-y", "server-files"]

[model_providers.magpie]
name = "magpie"
base_url = "http://127.0.0.1:15721/v1"
wire_api = "responses"

[desktop]
locale = "zh"

[projects."/Users/demo/work"]
trust_level = "trusted"
`
	wantLF := `# user config header
model = "m-first" # inline user comment on model
openai_base_url = "http://127.0.0.1:15721/v1"
model_catalog_json = "/Users/demo/.codex/custom-catalog.json"
# model = "commented-model-must-stay"

instructions = """
line one
model = "inside-multiline-must-stay"
[model_providers.flow]
"""
model_provider = "flow"

[plugins.browser]
enabled = true

[mcp_servers.files]
command = "npx"
args = ["-y", "server-files"]

[model_providers.magpie]
name = "magpie"
base_url = "http://127.0.0.1:15721/v1"
wire_api = "responses"

[desktop]
locale = "zh"

[projects."/Users/demo/work"]
trust_level = "trusted"

[model_providers.flow]
name = "Flow Router"
base_url = "https://gateway.example.test/v1"
wire_api = "chat"
env_key = "OPENAI_API_KEY"
requires_openai_auth = false
`

	for _, eolMode := range []string{"lf", "crlf"} {
		t.Run(eolMode, func(t *testing.T) {
			src, want := srcLF, wantLF
			if eolMode == "crlf" {
				src = strings.ReplaceAll(src, "\n", "\r\n")
				want = strings.ReplaceAll(want, "\n", "\r\n")
			}
			target, home, stateDir := newTestTarget(t)
			cfgPath := filepath.Join(home, ".codex", "config.toml")
			authPath := filepath.Join(home, ".codex", "auth.json")
			mustWriteFile(t, cfgPath, src)
			mustWriteFile(t, authPath, codexAuthFixture)
			req := requestForTest(ports.AgentCodex, "key-1", "m-first", "m-second")

			preview, err := target.Plan(context.Background(), req)
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(preview.Conflicts, []string{"model"}) ||
				!slices.Contains(preview.Added, "model_provider") ||
				!slices.Contains(preview.Added, "model_providers.flow") ||
				!slices.Contains(preview.Added, "OPENAI_API_KEY") {
				t.Fatalf("unexpected codex preview: %+v", preview)
			}
			assertPreviewSafe(t, preview, testSecret)
			if _, err := target.Apply(context.Background(), req, preview.Revision, false); err == nil {
				t.Fatal("codex model conflict applied without allowOverwrite")
			}
			if string(mustReadFile(t, cfgPath)) != src || string(mustReadFile(t, authPath)) != codexAuthFixture {
				t.Fatal("rejected codex apply modified config or auth")
			}

			_, res := applyOK(t, target, req, true)
			got := string(mustReadFile(t, cfgPath))
			if got != want {
				t.Fatalf("codex text merge did not preserve non-target lines byte-for-byte\nwant:\n%s\ngot:\n%s", want, got)
			}
			if res.BackupPath != cfgPath+".bak" || string(mustReadFile(t, res.BackupPath)) != src {
				t.Fatal("config.toml backup mismatch")
			}
			if string(mustReadFile(t, authPath+".bak")) != codexAuthFixture {
				t.Fatal("auth.json backup mismatch")
			}

			auth, err := decodeJSONObject(mustReadFile(t, authPath), maxConfigBytes)
			if err != nil || auth["OPENAI_API_KEY"] != testSecret || auth["auth_mode"] != "chatgpt" || auth["last_refresh"] != "2026-12-01T10:00:00Z" {
				t.Fatal("auth.json managed field or top-level metadata wrong")
			}
			origAuth, _ := decodeJSONObject([]byte(codexAuthFixture), maxConfigBytes)
			if !sameJSON(auth["tokens"], origAuth["tokens"]) || !sameJSON(auth["custom_user_field"], origAuth["custom_user_field"]) || len(auth) != len(origAuth)+1 {
				t.Fatal("OAuth tokens or custom auth fields not preserved")
			}
			assertTreeHasNoSecret(t, stateDir, testSecret, "oauth-access-token-value", "oauth-refresh-token-value")

			noop, err := target.Plan(context.Background(), req)
			if err != nil || len(noop.Added)+len(noop.Updated)+len(noop.Removed)+len(noop.Conflicts) != 0 {
				t.Fatalf("second identical Plan not empty: %+v %v", noop, err)
			}
			beforeNoopAuth := mustReadFile(t, authPath)
			noopRes, err := target.Apply(context.Background(), req, noop.Revision, false)
			if err != nil || noopRes.BackupPath != "" || string(mustReadFile(t, cfgPath)) != want || !bytes.Equal(mustReadFile(t, authPath), beforeNoopAuth) {
				t.Fatalf("no-op Apply rewrote files or created backup: %+v %v", noopRes, err)
			}
		})
	}
}

func TestCodexExistingFlowTableReplacedInPlace(t *testing.T) {
	src := `openai_base_url = "http://127.0.0.1:15721/v1"
model = "m-a"   # user spacing preserved
model_provider = "flow"

[model_providers.flow]
name = "UserOldFlow"
base_url = "https://other.example/v1"
wire_api = "responses"
extra_flow_key = "removed-with-whole-table"

# comment in inter-table gap

[[mcp_servers.tools]]
name = "x"
`
	want := `openai_base_url = "http://127.0.0.1:15721/v1"
model = "m-a"   # user spacing preserved
model_provider = "flow"

[model_providers.flow]
name = "Flow Router"
base_url = "https://gateway.example.test/v1"
wire_api = "chat"
env_key = "OPENAI_API_KEY"
requires_openai_auth = false

# comment in inter-table gap

[[mcp_servers.tools]]
name = "x"
`
	target, home, _ := newTestTarget(t)
	cfgPath := filepath.Join(home, ".codex", "config.toml")
	mustWriteFile(t, cfgPath, src)
	req := requestForTest(ports.AgentCodex, "key-1", "m-a")

	preview, err := target.Plan(context.Background(), req)
	if err != nil || !slices.Equal(preview.Conflicts, []string{"model_providers.flow"}) {
		t.Fatalf("expected only flow table conflict: %+v %v", preview, err)
	}
	if _, err := target.Apply(context.Background(), req, preview.Revision, false); err == nil {
		t.Fatal("user flow table overwritten without allowOverwrite")
	}
	applyOK(t, target, req, true)
	got := string(mustReadFile(t, cfgPath))
	if got != want {
		t.Fatalf("flow table in-place replacement mismatch\nwant:\n%s\ngot:\n%s", want, got)
	}
}

func TestCodexRootProviderAndAuthKeyConflicts(t *testing.T) {
	t.Run("root-model-provider-conflict", func(t *testing.T) {
		target, home, _ := newTestTarget(t)
		src := "model=\"m-a\"  # keep formatting\nmodel_provider = \"magpie\"\n"
		mustWriteFile(t, filepath.Join(home, ".codex", "config.toml"), src)
		req := requestForTest(ports.AgentCodex, "key-1", "m-a")
		preview, err := target.Plan(context.Background(), req)
		if err != nil || !slices.Equal(preview.Conflicts, []string{"model_provider"}) {
			t.Fatalf("expected model_provider conflict only: %+v %v", preview, err)
		}
		if _, err := target.Apply(context.Background(), req, preview.Revision, false); err == nil {
			t.Fatal("model_provider conflict not enforced")
		}
		applyOK(t, target, req, true)
		got := string(mustReadFile(t, filepath.Join(home, ".codex", "config.toml")))
		if !strings.Contains(got, "model=\"m-a\"  # keep formatting\n") || !strings.Contains(got, "model_provider = \"flow\"\n") {
			t.Fatal("root model formatting changed or model_provider not replaced")
		}
	})

	t.Run("auth-different-nonempty-conflict-and-managed-rotation", func(t *testing.T) {
		target, home, stateDir := newTestTarget(t)
		authPath := filepath.Join(home, ".codex", "auth.json")
		cfgPath := filepath.Join(home, ".codex", "config.toml")
		origAuth := `{"OPENAI_API_KEY":"user-existing-key","auth_mode":"apikey","tokens":{"access_token":"keep-oauth"}}`
		mustWriteFile(t, authPath, origAuth)
		req := requestForTest(ports.AgentCodex, "key-1", "m-a")

		preview, err := target.Plan(context.Background(), req)
		if err != nil || !slices.Equal(preview.Conflicts, []string{"OPENAI_API_KEY"}) {
			t.Fatalf("expected OPENAI_API_KEY conflict only: %+v %v", preview, err)
		}
		if _, err := target.Apply(context.Background(), req, preview.Revision, false); err == nil {
			t.Fatal("different non-empty auth key replaced without allowOverwrite")
		}
		if string(mustReadFile(t, authPath)) != origAuth || pathExists(cfgPath) {
			t.Fatal("rejected codex auth conflict modified files")
		}

		_, res := applyOK(t, target, req, true)
		if res.BackupPath != authPath+".bak" || string(mustReadFile(t, authPath+".bak")) != origAuth {
			t.Fatal("auth-only pre-existing backup path or bytes wrong")
		}
		auth, _ := decodeJSONObject(mustReadFile(t, authPath), maxConfigBytes)
		if auth["OPENAI_API_KEY"] != testSecret || auth["auth_mode"] != "apikey" {
			t.Fatal("auth merge failed after allowOverwrite")
		}
		assertTreeHasNoSecret(t, stateDir, testSecret)

		rotate := requestForTest(ports.AgentCodex, "key-2", "m-a")
		rotate.APIKey = testSecret2
		pRot, err := target.Plan(context.Background(), rotate)
		if err != nil || len(pRot.Conflicts) != 0 {
			t.Fatalf("managed auth key rotation conflicted: %+v %v", pRot, err)
		}
		applyOK(t, target, rotate, false)

		obj, _ := decodeJSONObject(mustReadFile(t, authPath), maxConfigBytes)
		obj["OPENAI_API_KEY"] = "external-manual-key"
		externalData, _ := marshalJSONObject(obj)
		mustWriteFile(t, authPath, string(externalData))
		pExt, err := target.Plan(context.Background(), rotate)
		if err != nil || !slices.Equal(pExt.Conflicts, []string{"OPENAI_API_KEY"}) {
			t.Fatalf("external auth edit did not conflict: %+v %v", pExt, err)
		}
	})

	t.Run("auth-empty-or-equal-value-no-conflict", func(t *testing.T) {
		for _, initial := range []string{`{"OPENAI_API_KEY":""}`, `{"OPENAI_API_KEY":"` + testSecret + `","keep":true}`} {
			target, home, _ := newTestTarget(t)
			authPath := filepath.Join(home, ".codex", "auth.json")
			mustWriteFile(t, authPath, initial)
			req := requestForTest(ports.AgentCodex, "key-1", "m-a")
			preview, err := target.Plan(context.Background(), req)
			if err != nil || len(preview.Conflicts) != 0 {
				t.Fatalf("empty/equal auth value conflicted: %+v %v", preview, err)
			}
			applyOK(t, target, req, false)
			if strings.Contains(initial, testSecret) && string(mustReadFile(t, authPath)) != initial {
				t.Fatal("identical auth value file was unnecessarily reformatted")
			}
		}
	})
}

func TestCodexInsertWithoutTablesAndClearManaged(t *testing.T) {
	t.Run("insert-before-no-table-and-no-trailing-newline", func(t *testing.T) {
		target, home, _ := newTestTarget(t)
		orig := `openai_base_url = "http://127.0.0.1:15721/v1"`
		mustWriteFile(t, filepath.Join(home, ".codex", "config.toml"), orig)
		req := requestForTest(ports.AgentCodex, "key-1", "m-a")
		preview, err := target.Plan(context.Background(), req)
		if err != nil || len(preview.Conflicts) != 0 {
			t.Fatalf("unexpected conflicts: %+v %v", preview, err)
		}
		applyOK(t, target, req, false)
		got := string(mustReadFile(t, filepath.Join(home, ".codex", "config.toml")))
		lines := splitLinesKeepEnds(got)
		layout, err := scanTomlLayout(lines)
		if err != nil || layout.modelIdx < 0 || layout.providerIdx < 0 || layout.modelIdx >= layout.rootEnd || layout.providerIdx >= layout.rootEnd {
			t.Fatal("inserted model/model_provider not in root table")
		}
		if !strings.Contains(got, orig+"\n") || !strings.Contains(got, "base_url = \""+testOrigin+"/v1\"\n") {
			t.Fatal("original root line or flow base_url missing")
		}
	})

	t.Run("clear-removes-only-managed-units", func(t *testing.T) {
		target, home, _ := newTestTarget(t)
		magpieBlock := "[model_providers.magpie]\nname = \"magpie\"\nbase_url = \"http://127.0.0.1:15721/v1\"\n"
		src := "model = \"devin/swe-2-1\"\nopenai_base_url = \"http://127.0.0.1:15721/v1\"\n\n" + magpieBlock
		mustWriteFile(t, filepath.Join(home, ".codex", "config.toml"), src)
		mustWriteFile(t, filepath.Join(home, ".codex", "auth.json"), codexAuthFixture)

		_, first := applyOK(t, target, requestForTest(ports.AgentCodex, "key-1", "m-a"), true)
		authAfterFirst := mustReadFile(t, filepath.Join(home, ".codex", "auth.json"))

		clearReq := requestForTest(ports.AgentCodex, "key-1")
		clearReq.Models = nil
		preview, err := target.Plan(context.Background(), clearReq)
		if err != nil || len(preview.Conflicts) != 0 || !slices.Contains(preview.Removed, "model") || !slices.Contains(preview.Removed, "model_provider") || !slices.Contains(preview.Removed, "model_providers.flow") {
			t.Fatalf("unexpected clear preview: %+v %v", preview, err)
		}
		applyOK(t, target, clearReq, false)

		cfgAfter := string(mustReadFile(t, first.Path))
		layout, err := scanTomlLayout(splitLinesKeepEnds(cfgAfter))
		if err != nil || layout.modelIdx >= 0 || layout.providerIdx >= 0 || layout.flowFound {
			t.Fatalf("managed root/table lines still present after clear: %+v %v", layout, err)
		}
		if !strings.Contains(cfgAfter, `openai_base_url = "http://127.0.0.1:15721/v1"`+"\n") || !strings.Contains(cfgAfter, magpieBlock) {
			t.Fatal("clear removed non-managed lines")
		}
		if !bytes.Equal(mustReadFile(t, filepath.Join(home, ".codex", "auth.json")), authAfterFirst) {
			t.Fatal("clear unexpectedly rewrote auth.json")
		}
	})
}

func TestCodexQuotedKeysAndLiteralStrings(t *testing.T) {
	target, home, _ := newTestTarget(t)
	src := "'model' = 'm-a'\n\"model_provider\" = 'flow'\nopenai_base_url = \"http://x/v1\"\n"
	mustWriteFile(t, filepath.Join(home, ".codex", "config.toml"), src)
	req := requestForTest(ports.AgentCodex, "key-1", "m-a")
	preview, err := target.Plan(context.Background(), req)
	if err != nil || len(preview.Conflicts) != 0 || len(preview.Updated) != 0 {
		t.Fatalf("quoted/literal equivalent root values treated as changes: %+v %v", preview, err)
	}
	applyOK(t, target, req, false)
	got := string(mustReadFile(t, filepath.Join(home, ".codex", "config.toml")))
	if !strings.HasPrefix(got, src) {
		t.Fatal("existing equivalent root lines not preserved verbatim")
	}
}
