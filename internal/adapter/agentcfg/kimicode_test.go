package agentcfg

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"flow-router/internal/domain/catalog"
	"flow-router/internal/ports"
)

func kimiPath(home string) string { return filepath.Join(home, ".kimi-code", "config.toml") }

const kimiUserFixture = `default_model = "kimi-code/k3" # keep comment
telemetry = true

[providers."managed:kimi-code"]
type = "kimi"
base_url = "https://api.kimi.com/coding/v1"
api_key = ""

[models."kimi-code/k3"]
provider = "managed:kimi-code"
model = "k3"
max_context_size = 262144
capabilities = [
  "thinking",
  "tool_use",
]

[[hooks]]
event = "x"
command = "y"

[providers.magpie]
type = "kimi"
base_url = "http://127.0.0.1:3425/v1"

[providers.magpie.env]
KIMI_API_KEY = "env-style"

[models."magpie/notes"]
provider = "magpie"
model = "notes"
max_context_size = 1
prompt = """
[models."flow/not-a-real-header"]
default_model = "fake"
"""

[thinking]
enabled = true
effort = "high"
`

func kimiBlockBodiesByName(t *testing.T, data []byte, parts ...string) []string {
	t.Helper()
	lines := splitLinesKeepEnds(string(data))
	blocks, err := scanKimiBlocks(lines)
	if err != nil {
		t.Fatal(err)
	}
	idx, err := kimiFindBlock(blocks, parts...)
	if err != nil || idx < 0 {
		t.Fatalf("block %v not found: %v", parts, err)
	}
	return kimiBlockBodies(lines, blocks[idx])
}

func TestKimiCodeAppendsBlocksAndPreservesEverythingElse(t *testing.T) {
	for _, eol := range []string{"\n", "\r\n"} {
		target, home, _ := newTestTarget(t)
		fixture := strings.ReplaceAll(kimiUserFixture, "\n", eol)
		mustWriteFile(t, kimiPath(home), fixture)
		mB := modelForTest("m-b")
		mB.SupportsReasoning = false
		req := requestForTest(ports.AgentKimiCode, "key-1", "m-a", "m-b")
		req.Models = []catalog.Model{modelForTest("m-a"), mB}

		preview, err := target.Plan(context.Background(), req)
		if err != nil || !slices.Equal(preview.Added, []string{"flow", "flow/m-a", "flow/m-b"}) {
			t.Fatalf("eol=%q unexpected kimi preview: %+v %v", eol, preview, err)
		}
		out := preview.Files[0].Content
		if !strings.HasPrefix(out, fixture+eol) {
			t.Fatalf("eol=%q original content must be preserved byte-for-byte before the appended blocks:\n%s", eol, out)
		}
		if strings.Count(out, "[models.\"flow/not-a-real-header\"]") != 1 || !strings.Contains(out, "default_model = \"fake\"") {
			t.Fatal("header-like text inside multi-line string must stay exactly as written and never become a managed block")
		}
		_, res := applyOK(t, target, req, false)
		if res.BackupPath == "" || string(mustReadFile(t, res.BackupPath)) != fixture {
			t.Fatalf("eol=%q backup mismatch", eol)
		}
		written := mustReadFile(t, res.Path)
		assertPreviewFilesMatchWritten(t, preview, []string{res.Path})
		if !slices.Equal(kimiBlockBodiesByName(t, written, "providers", "flow"), []string{
			`type = "openai"`, `base_url = "` + testOrigin + `/v1"`, `api_key = "` + testSecret + `"`,
		}) {
			t.Fatalf("eol=%q provider block wrong: %v", eol, kimiBlockBodiesByName(t, written, "providers", "flow"))
		}
		if !slices.Equal(kimiBlockBodiesByName(t, written, "models", "flow/m-a"), []string{
			`provider = "flow"`, `model = "m-a"`, `display_name = "Model m-a"`, `max_context_size = 200000`, `max_output_size = 64000`,
			`capabilities = ["thinking", "image_in", "tool_use"]`, `support_efforts = ["low", "high", "max"]`, `default_effort = "high"`,
		}) {
			t.Fatalf("eol=%q m-a block wrong: %v", eol, kimiBlockBodiesByName(t, written, "models", "flow/m-a"))
		}
		mb := kimiBlockBodiesByName(t, written, "models", "flow/m-b")
		if slices.Contains(mb, `support_efforts = ["low", "high", "max"]`) || mb[5] != `capabilities = ["image_in", "tool_use"]` {
			t.Fatalf("eol=%q non-reasoning m-b block wrong: %v", eol, mb)
		}
		for _, want := range []string{"[providers.magpie.env]", `KIMI_API_KEY = "env-style"`, `default_model = "kimi-code/k3" # keep comment`, "[[hooks]]", "[thinking]"} {
			if !strings.Contains(string(written), want) {
				t.Fatalf("eol=%q lost %q", eol, want)
			}
		}
	}
}

func TestKimiCodeRewritesInPlaceAndRemovesOnlyManagedBlocks(t *testing.T) {
	target, home, _ := newTestTarget(t)
	path := kimiPath(home)
	fixture := `[providers.magpie]
type = "kimi"
base_url = "http://127.0.0.1:3425/v1"

[providers.flow]
type = "openai"   # user comment
timeout = 30
base_url = "https://user.example/v1"
api_key = "user-key"

[models."flow/user-m"]
provider = "flow"
model = "user-m"
max_context_size = 1000
custom_key = "keep"

[models."flow/a"]
provider = "flow"
model = "a"
max_context_size = 1
`
	mustWriteFile(t, path, fixture)

	req := requestForTest(ports.AgentKimiCode, "key-1", "a", "new")
	preview, err := target.Plan(context.Background(), req)
	if err != nil || !slices.Equal(preview.Added, []string{"flow/new"}) || !slices.Equal(preview.Updated, []string{"flow", "flow/a"}) || !slices.Equal(preview.Conflicts, []string{"flow", "flow/a"}) {
		t.Fatalf("unexpected kimi preview: %+v %v", preview, err)
	}
	if _, err := target.Apply(context.Background(), req, preview.Revision, false); err == nil {
		t.Fatal("unmanaged conflicting block applied without overwrite")
	}
	if string(mustReadFile(t, path)) != fixture {
		t.Fatal("rejected apply modified config.toml")
	}
	applyOK(t, target, req, true)
	written := string(mustReadFile(t, path))
	provider := kimiBlockBodiesByName(t, []byte(written), "providers", "flow")
	if !slices.Equal(provider, []string{`type = "openai"   # user comment`, `timeout = 30`, `base_url = "` + testOrigin + `/v1"`, `api_key = "` + testSecret + `"`}) {
		t.Fatalf("provider block must keep unknown keys and inline comments, replace managed keys in place: %v", provider)
	}
	if !strings.Contains(written, "[models.\"flow/user-m\"]\nprovider = \"flow\"\nmodel = \"user-m\"\nmax_context_size = 1000\ncustom_key = \"keep\"\n") {
		t.Fatalf("unmanaged model block modified:\n%s", written)
	}
	if !strings.Contains(written, "[models.\"flow/new\"]") || !strings.Contains(written, "display_name = \"Model a\"") {
		t.Fatalf("new/updated model blocks missing:\n%s", written)
	}

	keepA := requestForTest(ports.AgentKimiCode, "key-1", "a")
	pKeep, err := target.Plan(context.Background(), keepA)
	if err != nil || !slices.Equal(pKeep.Removed, []string{"flow/new"}) {
		t.Fatalf("deselected managed block not removed: %+v %v", pKeep, err)
	}
	applyOK(t, target, keepA, false)

	clear := requestForTest(ports.AgentKimiCode, "key-1")
	pClear, err := target.Plan(context.Background(), clear)
	if err != nil || !slices.Equal(pClear.Removed, []string{"flow/a"}) {
		t.Fatalf("provider must survive while unmanaged flow models remain: %+v %v", pClear, err)
	}
	applyOK(t, target, clear, false)
	written = string(mustReadFile(t, path))
	if strings.Contains(written, "[models.\"flow/a\"]") || strings.Contains(written, "[models.\"flow/new\"]") || !strings.Contains(written, "[providers.flow]") || !strings.Contains(written, "custom_key = \"keep\"") {
		t.Fatalf("clear must only drop managed blocks:\n%s", written)
	}
	if pIdle, err := target.Plan(context.Background(), clear); err != nil || len(pIdle.Added)+len(pIdle.Updated)+len(pIdle.Removed) != 0 {
		t.Fatalf("cleared state must be idle: %+v %v", pIdle, err)
	}
}

func TestKimiCodeRejectsDuplicateBlocks(t *testing.T) {
	for _, fixture := range []string{
		"[providers.flow]\napi_key = \"a\"\n[providers.flow]\napi_key = \"b\"\n",
		"[models.\"flow/a\"]\nmodel = \"a\"\n[models.\"flow/a\"]\nmodel = \"b\"\n",
	} {
		target, home, _ := newTestTarget(t)
		mustWriteFile(t, kimiPath(home), fixture)
		if _, err := target.Plan(context.Background(), requestForTest(ports.AgentKimiCode, "key-1", "a")); err == nil {
			t.Fatalf("ambiguous kimi config accepted: %q", fixture)
		}
		if string(mustReadFile(t, kimiPath(home))) != fixture {
			t.Fatal("rejected kimi config modified")
		}
	}
}

func TestKimiCodeQuotedManagedKeysAreReplacedInPlace(t *testing.T) {
	target, home, _ := newTestTarget(t)
	fixture := "[providers.flow]\n\"type\" = 'kimi'\n'api_key' = \"old\"\n"
	mustWriteFile(t, kimiPath(home), fixture)
	applyOK(t, target, requestForTest(ports.AgentKimiCode, "key-1", "a"), true)
	written := string(mustReadFile(t, kimiPath(home)))
	if strings.Count(written, "api_key") != 1 || strings.Count(written, "type") != 1 || !strings.Contains(written, `api_key = "`+testSecret+`"`) {
		t.Fatalf("quoted managed keys must be replaced, never duplicated:\n%s", written)
	}
	if !slices.Equal(kimiBlockBodiesByName(t, []byte(written), "providers", "flow"), []string{`type = "openai"`, `api_key = "` + testSecret + `"`, `base_url = "` + testOrigin + `/v1"`}) {
		t.Fatalf("quoted keys must be replaced in place (user key order kept) and missing keys appended: %v", kimiBlockBodiesByName(t, []byte(written), "providers", "flow"))
	}
}
