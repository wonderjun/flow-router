package agentcfg

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"flow-router/internal/ports"
)

func codexValidRevisionForTest(t *testing.T, target *Target, home string, req ports.AgentSyncRequest) string {
	t.Helper()
	spec, err := specFor(ports.AgentCodex)
	if err != nil {
		t.Fatal(err)
	}
	snap, err := target.readSnapshot(context.Background(), spec)
	if err != nil {
		t.Fatal(err)
	}
	return previewRevision(target.gatewayOrigin, filepath.Join(home, ".codex", "config.toml"), req, snap)
}

func TestCodexNonSingleLineRootValueFailClosed(t *testing.T) {
	fixtures := map[string]string{
		"multiline-basic-model":          "model = \"\"\"\nswe-1\"\"\"\nmodel_provider = \"flow\"\n",
		"multiline-literal-provider":     "model = \"m-a\"\nmodel_provider = '''\nflow'''\n",
		"triple-quoted-single-line":      "model = \"\"\"m-a\"\"\"\n",
		"array-value":                    "model = [\"m-a\"]\n",
		"inline-table-value":             "model = { id = \"m-a\" }\n",
		"integer-and-bool-values":        "model = 42\nmodel_provider = true\n",
		"string-with-trailing-garbage":   "model = \"m-a\" extra\n",
		"multiline-provider-after-table": "model = \"m-a\"\nmodel_provider = \"\"\"\nflow\"\"\"\n\n[desktop]\nx = 1\n",
	}
	for name, fixture := range fixtures {
		t.Run(name, func(t *testing.T) {
			target, home, stateDir := newTestTarget(t)
			cfgPath := filepath.Join(home, ".codex", "config.toml")
			authPath := filepath.Join(home, ".codex", "auth.json")
			mustWriteFile(t, cfgPath, fixture)
			mustWriteFile(t, authPath, codexAuthFixture)
			req := requestForTest(ports.AgentCodex, "key-1", "m-a")

			if _, err := target.Plan(context.Background(), req); err == nil || !strings.Contains(err.Error(), "配置格式不受支持") {
				t.Fatalf("Plan did not fail closed on non-single-line root value: %v", err)
			}
			rev := codexValidRevisionForTest(t, target, home, req)
			if _, err := target.Apply(context.Background(), req, rev, true); err == nil || !strings.Contains(err.Error(), "配置格式不受支持") {
				t.Fatalf("Apply did not fail closed even with valid revision: %v", err)
			}

			clearReq := req
			clearReq.Models = nil
			clearRev := codexValidRevisionForTest(t, target, home, clearReq)
			if _, err := target.Apply(context.Background(), clearReq, clearRev, true); err == nil || !strings.Contains(err.Error(), "配置格式不受支持") {
				t.Fatalf("clear-mode Apply did not fail closed: %v", err)
			}

			if string(mustReadFile(t, cfgPath)) != fixture || string(mustReadFile(t, authPath)) != codexAuthFixture {
				t.Fatal("fail-closed path modified config.toml or auth.json bytes")
			}
			if pathExists(cfgPath+".bak") || pathExists(authPath+".bak") || pathExists(stateFilePath(stateDir, ports.AgentCodex)) {
				t.Fatal("fail-closed path created backup or ownership state")
			}
			entries, err := os.ReadDir(filepath.Join(home, ".codex"))
			if err != nil || len(entries) != 2 {
				t.Fatal("fail-closed path created extra files in .codex")
			}
		})
	}
}

func TestCodexFlowTableHeaderVariantsReplacedInPlace(t *testing.T) {
	headers := []string{
		`["model_providers".flow]`,
		`[model_providers . flow]`,
		`[ "model_providers" . flow ]`,
		`['model_providers' . "flow"]`,
		`["model_providers".'flow']`,
		`[  'model_providers' . 'flow'  ]`,
	}
	prefix := "openai_base_url = \"http://127.0.0.1:15721/v1\"\nmodel = \"m-a\"\nmodel_provider = \"flow\"\n\n"
	suffix := "\n# keep inter-table comment\n\n[model_providers.magpie]\nbase_url = \"http://127.0.0.1:15721/v1\"\nwire_api = \"responses\"\n"
	canonical := "[model_providers.flow]\n" +
		"name = \"Flow Router\"\n" +
		"base_url = \"" + testOrigin + "/v1\"\n" +
		"wire_api = \"chat\"\n" +
		"env_key = \"OPENAI_API_KEY\"\n" +
		"requires_openai_auth = false\n"
	want := prefix + canonical + suffix

	for i, header := range headers {
		t.Run(header, func(t *testing.T) {
			if got := tableHeaderName(header); got != "model_providers.flow" {
				t.Fatalf("variant %d header name normalized wrong: %q", i, got)
			}
			src := prefix + header + "\nname = \"UserOldFlow\"\nbase_url = \"https://old.example/v1\"\nwire_api = \"responses\"\n" + suffix
			target, home, _ := newTestTarget(t)
			cfgPath := filepath.Join(home, ".codex", "config.toml")
			mustWriteFile(t, cfgPath, src)
			req := requestForTest(ports.AgentCodex, "key-1", "m-a")

			preview, err := target.Plan(context.Background(), req)
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(preview.Conflicts, []string{"model_providers.flow"}) || slices.Contains(preview.Added, "model_providers.flow") {
				t.Fatalf("variant not treated as existing flow table: %+v", preview)
			}
			if _, err := target.Apply(context.Background(), req, preview.Revision, false); err == nil {
				t.Fatal("variant flow table conflict bypassed allowOverwrite")
			}
			applyOK(t, target, req, true)
			got := string(mustReadFile(t, cfgPath))
			if got != want {
				t.Fatalf("variant %d did not replace in place byte-for-byte outside table\nwant:\n%s\ngot:\n%s", i, want, got)
			}
			layout, err := scanTomlLayout(splitLinesKeepEnds(got))
			if err != nil || !layout.flowFound {
				t.Fatal("merged output layout not parseable with flow table")
			}
			flowHeaders := 0
			for _, line := range splitLinesKeepEnds(got) {
				if parts, err := tableHeaderParts(line); err == nil && len(parts) == 2 && parts[0] == "model_providers" && parts[1] == "flow" {
					flowHeaders++
				}
			}
			if flowHeaders != 1 {
				t.Fatalf("flow table header count = %d, want 1", flowHeaders)
			}
		})
	}
}

func TestCodexFlowTableHeaderDuplicatesAndLookalikes(t *testing.T) {
	t.Run("equivalent-quoted-headers-duplicate-fails-closed", func(t *testing.T) {
		src := "[\"model_providers\".flow]\nname = \"a\"\n\n[model_providers . flow]\nname = \"b\"\n"
		target, home, _ := newTestTarget(t)
		cfgPath := filepath.Join(home, ".codex", "config.toml")
		mustWriteFile(t, cfgPath, src)
		req := requestForTest(ports.AgentCodex, "key-1", "m-a")
		if _, err := target.Plan(context.Background(), req); err == nil {
			t.Fatal("duplicate flow tables via variant headers accepted")
		}
		rev := codexValidRevisionForTest(t, target, home, req)
		if _, err := target.Apply(context.Background(), req, rev, true); err == nil {
			t.Fatal("Apply accepted duplicate variant flow tables")
		}
		if string(mustReadFile(t, cfgPath)) != src {
			t.Fatal("duplicate-header rejection modified file")
		}
	})

	t.Run("single-quoted-dotted-key-is-distinct-table", func(t *testing.T) {
		literalBlock := "[\"model_providers.flow\"]\nname = \"literal-dot-table\"\nkeep = 1\n"
		src := "model = \"m-a\"\nmodel_provider = \"flow\"\n\n" + literalBlock
		target, home, _ := newTestTarget(t)
		cfgPath := filepath.Join(home, ".codex", "config.toml")
		mustWriteFile(t, cfgPath, src)
		req := requestForTest(ports.AgentCodex, "key-1", "m-a")
		preview, err := target.Plan(context.Background(), req)
		if err != nil || len(preview.Conflicts) != 0 || !slices.Contains(preview.Added, "model_providers.flow") {
			t.Fatalf("literal dotted key was mistaken for nested flow table: %+v %v", preview, err)
		}
		applyOK(t, target, req, false)
		got := string(mustReadFile(t, cfgPath))
		if !strings.Contains(got, literalBlock) || !strings.Contains(got, "[model_providers.flow]\nname = \"Flow Router\"") {
			t.Fatal("literal dotted-key table or appended flow table missing")
		}
	})

	t.Run("malformed-table-key-segments-fail-closed", func(t *testing.T) {
		for _, header := range []string{"[model_providers.]", `["model_providers" "flow"]`, "[model_providers.!bad]"} {
			src := "model = \"m-a\"\n\n" + header + "\nname = \"x\"\n"
			target, home, _ := newTestTarget(t)
			cfgPath := filepath.Join(home, ".codex", "config.toml")
			mustWriteFile(t, cfgPath, src)
			req := requestForTest(ports.AgentCodex, "key-1", "m-a")
			if _, err := target.Plan(context.Background(), req); err == nil || !strings.Contains(err.Error(), "配置格式不受支持") {
				t.Fatalf("invalid header segments accepted by Plan: %q", header)
			}
			rev := codexValidRevisionForTest(t, target, home, req)
			if _, err := target.Apply(context.Background(), req, rev, true); err == nil {
				t.Fatalf("invalid header segments accepted by Apply: %q", header)
			}
			if !bytes.Equal(mustReadFile(t, cfgPath), []byte(src)) {
				t.Fatal("malformed header rejection modified config")
			}
		}
	})

	t.Run("array-table-flow-fail-closed", func(t *testing.T) {
		src := "model = \"m-a\"\n\n[[model_providers.flow]]\nname = \"x\"\n"
		target, home, _ := newTestTarget(t)
		cfgPath := filepath.Join(home, ".codex", "config.toml")
		mustWriteFile(t, cfgPath, src)
		req := requestForTest(ports.AgentCodex, "key-1", "m-a")
		if _, err := target.Plan(context.Background(), req); err == nil || !strings.Contains(err.Error(), "配置格式不受支持") {
			t.Fatalf("array-table flow accepted by Plan: %v", err)
		}
		rev := codexValidRevisionForTest(t, target, home, req)
		if _, err := target.Apply(context.Background(), req, rev, true); err == nil {
			t.Fatal("array-table flow accepted by Apply")
		}
		if !bytes.Equal(mustReadFile(t, cfgPath), []byte(src)) {
			t.Fatal("array-table flow rejection modified config")
		}
	})
}

func TestCodexRootReplacePreservesInlineCommentAndOwnership(t *testing.T) {
	src := "model = \"old#hash\" # 保留根注释\nmodel_provider = \"magpie\"  # 保留 provider 注释\nopenai_base_url = \"http://127.0.0.1:15721/v1\"\n"
	want := "model = \"m-a\" # 保留根注释\nmodel_provider = \"flow\"  # 保留 provider 注释\nopenai_base_url = \"http://127.0.0.1:15721/v1\"\n\n" +
		"[model_providers.flow]\nname = \"Flow Router\"\nbase_url = \"" + testOrigin + "/v1\"\nwire_api = \"chat\"\nenv_key = \"OPENAI_API_KEY\"\nrequires_openai_auth = false\n"
	target, home, _ := newTestTarget(t)
	cfgPath := filepath.Join(home, ".codex", "config.toml")
	mustWriteFile(t, cfgPath, src)
	req := requestForTest(ports.AgentCodex, "key-1", "m-a")

	applyOK(t, target, req, true)
	if got := string(mustReadFile(t, cfgPath)); got != want {
		t.Fatalf("inline comments not preserved on root replace\nwant:\n%s\ngot:\n%s", want, got)
	}

	noop, err := target.Plan(context.Background(), req)
	if err != nil || len(noop.Added)+len(noop.Updated)+len(noop.Removed)+len(noop.Conflicts) != 0 {
		t.Fatalf("comment-preserving ownership did not survive reread: %+v %v", noop, err)
	}
	res, err := target.Apply(context.Background(), req, noop.Revision, false)
	if err != nil || res.BackupPath != "" || string(mustReadFile(t, cfgPath)) != want {
		t.Fatalf("comment-preserving no-op Apply rewrote file: %+v %v", res, err)
	}
}
