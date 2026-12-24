package agentcfg

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"flow-router/internal/ports"
)

func assertPreviewFilesMatchWritten(t *testing.T, preview ports.AgentPreview, wantPaths []string) {
	t.Helper()
	if len(preview.Files) != len(wantPaths) {
		t.Fatalf("preview files count = %d, want %d: %+v", len(preview.Files), len(wantPaths), preview.Files)
	}
	gotPaths := make([]string, 0, len(preview.Files))
	for _, f := range preview.Files {
		if !filepath.IsAbs(f.Path) {
			t.Fatalf("preview file path not absolute: %q", f.Path)
		}
		gotPaths = append(gotPaths, f.Path)
		written := mustReadFile(t, f.Path)
		if string(written) != f.Content {
			t.Fatalf("preview content != written bytes for %s:\npreview=%q\nwritten=%q", f.Path, f.Content, string(written))
		}
	}
	if !slices.Equal(gotPaths, wantPaths) {
		t.Fatalf("preview file paths/order = %v, want %v", gotPaths, wantPaths)
	}
}

func TestPlanPreviewFilesMatchApplyOutputWithPlaintext(t *testing.T) {
	for _, tc := range []struct {
		agent     ports.AgentKind
		names     []string
		wantLangs []string
	}{
		{ports.AgentJushu, []string{"models.json"}, []string{"json"}},
		{ports.AgentWorkbuddy, []string{"models.json"}, []string{"json"}},
		{ports.AgentCodex, []string{"config.toml", "auth.json"}, []string{"toml", "json"}},
	} {
		t.Run(string(tc.agent), func(t *testing.T) {
			target, home, _ := newTestTarget(t)
			req := requestForTest(tc.agent, "key-1", "m-alpha", "m-beta")
			preview, err := target.Plan(context.Background(), req)
			if err != nil {
				t.Fatal(err)
			}
			assertPreviewSafe(t, preview, testSecret)

			dirParts := map[ports.AgentKind]string{
				ports.AgentJushu:     ".jushu",
				ports.AgentWorkbuddy: ".workbuddy",
				ports.AgentCodex:     ".codex",
			}[tc.agent]
			wantPaths := make([]string, 0, len(tc.names))
			for i, name := range tc.names {
				wantPaths = append(wantPaths, filepath.Join(home, dirParts, name))
				if preview.Files[i].Language != tc.wantLangs[i] {
					t.Fatalf("file %d language = %q, want %q", i, preview.Files[i].Language, tc.wantLangs[i])
				}
			}

			if _, err := target.Apply(context.Background(), req, preview.Revision, false); err != nil {
				t.Fatalf("Apply failed: %v", err)
			}
			assertPreviewFilesMatchWritten(t, preview, wantPaths)

			switch tc.agent {
			case ports.AgentJushu, ports.AgentWorkbuddy:
				if !strings.Contains(preview.Files[0].Content, testSecret) {
					t.Fatal("models.json preview must contain real apiKey plaintext")
				}
			case ports.AgentCodex:
				if !strings.Contains(preview.Files[1].Content, testSecret) || !strings.Contains(preview.Files[1].Content, `"OPENAI_API_KEY"`) {
					t.Fatal("codex auth.json preview must contain real OPENAI_API_KEY plaintext")
				}
				if strings.Contains(preview.Files[0].Content, testSecret) || !strings.Contains(preview.Files[0].Content, `model = "m-alpha"`) {
					t.Fatal("codex config.toml preview must be raw toml using env_key, without plaintext key")
				}
			}
		})
	}
}

func TestPlanPreviewFilesOnEmptySelectionClearAndAbsentTarget(t *testing.T) {
	t.Run("jushu clear removes managed provider and shows remaining full file", func(t *testing.T) {
		target, home, _ := newTestTarget(t)
		seed := requestForTest(ports.AgentJushu, "key-1", "m-alpha")
		applyOK(t, target, seed, false)
		cfgPath := filepath.Join(home, ".jushu", "models.json")
		obj, err := decodeJSONObject(mustReadFile(t, cfgPath), maxConfigBytes)
		if err != nil {
			t.Fatal(err)
		}
		obj["defaultModel"] = "deepseek/deepseek-flash"
		merged, err := marshalJSONObject(obj)
		if err != nil {
			t.Fatal(err)
		}
		mustWriteFile(t, cfgPath, string(merged))

		clearReq := requestForTest(ports.AgentJushu, "key-1")
		clearReq.Models = nil
		preview, err := target.Plan(context.Background(), clearReq)
		if err != nil {
			t.Fatal(err)
		}
		assertPreviewSafe(t, preview, testSecret)
		if _, err := target.Apply(context.Background(), clearReq, preview.Revision, false); err != nil {
			t.Fatalf("clear Apply failed: %v", err)
		}
		assertPreviewFilesMatchWritten(t, preview, []string{cfgPath})
		if !strings.Contains(preview.Files[0].Content, "deepseek/deepseek-flash") || strings.Contains(preview.Files[0].Content, `"flow"`) {
			t.Fatalf("clear preview must show post-delete full content preserving defaultModel: %q", preview.Files[0].Content)
		}
	})

	t.Run("codex clear shows post-delete config and unchanged auth", func(t *testing.T) {
		target, home, _ := newTestTarget(t)
		seed := requestForTest(ports.AgentCodex, "key-1", "m-alpha")
		applyOK(t, target, seed, false)
		clearReq := requestForTest(ports.AgentCodex, "key-1")
		clearReq.Models = nil
		preview, err := target.Plan(context.Background(), clearReq)
		if err != nil {
			t.Fatal(err)
		}
		assertPreviewSafe(t, preview, testSecret)
		if _, err := target.Apply(context.Background(), clearReq, preview.Revision, false); err != nil {
			t.Fatalf("clear Apply failed: %v", err)
		}
		assertPreviewFilesMatchWritten(t, preview, []string{
			filepath.Join(home, ".codex", "config.toml"),
			filepath.Join(home, ".codex", "auth.json"),
		})
		if strings.Contains(preview.Files[0].Content, "model_providers.flow") || !strings.Contains(preview.Files[1].Content, testSecret) {
			t.Fatalf("codex clear preview content unexpected: %+v", preview.Files)
		}
	})

	t.Run("codex non-existent target with empty selection emits no files", func(t *testing.T) {
		target, _, _ := newTestTarget(t)
		req := requestForTest(ports.AgentCodex, "key-1")
		req.Models = nil
		preview, err := target.Plan(context.Background(), req)
		if err != nil {
			t.Fatal(err)
		}
		if len(preview.Files) != 0 {
			t.Fatalf("no file will be written on absent target clear, got %+v", preview.Files)
		}
	})
}

func TestPreviewFilesHelperFiltersOrdersAndPreservesRawBytes(t *testing.T) {
	spec, err := specFor(ports.AgentCodex)
	if err != nil {
		t.Fatal(err)
	}
	compactAuth := `{"OPENAI_API_KEY":"` + testSecret + `","note":"compact  no  indent"}`
	files := map[string]targetFile{
		"auth.json":   {Data: []byte(compactAuth), Exists: true},
		"config.toml": {Data: []byte("model = \"m1\"\n"), Exists: false},
		"extra.json":  {Data: []byte(`{"x":1}`), Exists: true},
	}
	out := previewFiles(spec, files)
	if len(out) != 1 || out[0].Path != "auth.json" || out[0].Language != "json" || out[0].Content != compactAuth {
		t.Fatalf("previewFiles output = %+v, want exact raw auth.json only", out)
	}

	files["config.toml"] = targetFile{Data: []byte("model = \"m1\"\r\n"), Exists: true}
	out = previewFiles(spec, files)
	if len(out) != 2 || out[0].Path != "config.toml" || out[0].Language != "toml" || out[1].Path != "auth.json" {
		t.Fatalf("previewFiles order must follow spec.fileNames: %+v", out)
	}

	custom := targetSpec{fileNames: []string{"a.json", "b.toml", "c.conf"}}
	out = previewFiles(custom, map[string]targetFile{
		"a.json":      {Data: []byte(`{"k":"v"}`), Exists: true},
		"b.toml":      {Data: []byte("k = \"v\""), Exists: true},
		"c.conf":      {Data: []byte("raw"), Exists: true},
		"absent.json": {Data: []byte(`{"no":1}`), Exists: false},
	})
	if len(out) != 3 {
		t.Fatalf("custom previewFiles out=%+v", out)
	}
	if out[0].Language != "json" || out[1].Language != "toml" || out[2].Language != "" {
		t.Fatalf("Language mapping wrong: %+v", out)
	}
}
