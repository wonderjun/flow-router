package apikeys

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	domainapikey "flow-router/internal/domain/apikey"
	"flow-router/internal/domain/catalog"
)

func b4TestNow() time.Time {
	return time.Date(2026, 11, 29, 12, 0, 0, 0, time.FixedZone("CST", 8*3600))
}

func b4TestGroups() []catalog.Group {
	return []catalog.Group{{PlatformGroupID: "g1", GroupCode: "premium", GroupName: "优选线路"}}
}

func b4TestKey() domainapikey.Key {
	limit := "100.25"
	last := b4TestNow().Add(-time.Hour)
	return domainapikey.Key{
		KeyID: "key-1", Name: "生产密钥", Description: "服务端调用", KeyPrefix: "fk-ab****",
		CreditLimit: &limit, CreditUsed: "12.5", ExpireAt: b4TestNow().AddDate(0, 0, 10),
		Status: domainapikey.StatusActive, LastUsedAt: &last, CreatedAt: b4TestNow().AddDate(0, 0, -2),
		PlatformGroupIDs: []string{"g1"},
	}
}

func TestBuildLoadingEmptyAndErrorRetryAreDistinct(t *testing.T) {
	state := State{}
	model := Model{KeyLoading: true}
	retries := 0
	actions := Actions{RetryKeys: func() { retries++ }}
	tt := ui.NewTester(func(c *ui.Context) {
		Build(c, model, &state, "", actions, b4TestNow(), b4TestNow().Location())
	}, 960, 640)
	tt.Frame()
	if !tt.HasText("正在加载密钥与授权目录") || tt.HasText("还没有 API Key") {
		t.Fatalf("loading state not distinct: %q", tt.Texts())
	}
	model = Model{KeyReady: true}
	tt.Frame()
	if !tt.HasText("还没有 API Key") {
		t.Fatalf("empty state missing: %q", tt.Texts())
	}
	model = Model{KeyErr: errors.New("offline")}
	tt.Frame()
	if !tt.HasText("密钥加载失败：offline") || !tt.HasText("重试") {
		t.Fatalf("error state missing: %q", tt.Texts())
	}
	_ = tt.Click("重试")
	if retries != 1 {
		t.Fatalf("retries = %d, want 1", retries)
	}
}

func TestBuildMetadataStableRowsAndMinimumBothThemes(t *testing.T) {
	now := b4TestNow()
	expired := b4TestKey()
	expired.KeyID, expired.Name, expired.ExpireAt = "key-2", "过期密钥", now.Add(-time.Hour)
	revoked := b4TestKey()
	revoked.KeyID, revoked.Name, revoked.Status = "key-3", "吊销密钥", domainapikey.StatusRevoked
	state := State{}
	opened := ""
	model := Model{KeyReady: true, KeyHasData: true, Keys: []domainapikey.Key{b4TestKey(), expired, revoked}, Groups: b4TestGroups()}
	actions := Actions{OpenExamples: func(id string) { opened = id }}
	tt := ui.NewTester(func(c *ui.Context) {
		Build(c, model, &state, "", actions, now, now.Location())
	}, 1200, 780)
	tt.Frame()
	tt.Frame()
	for _, text := range []string{
		"生产密钥", "fk-ab****", "服务端调用", "授权分组：优选线路", "已用 12.5 · 上限 100.25",
		"到期：", "最近使用：", "active", "expired", "revoked", "仅前缀",
	} {
		if !tt.HasText(text) {
			t.Fatalf("missing %q: %q", text, tt.Texts())
		}
	}
	if tt.HasText("fk-real-secret") {
		t.Fatal("metadata view contained a plaintext secret")
	}
	for i, want := range []string{"key-1", "key-2", "key-3"} {
		if got := state.Rows.Key(i); got != want {
			t.Fatalf("row %d key = %v, want %s", i, got, want)
		}
	}
	_ = tt.Click("调用示例")
	if opened != "key-1" {
		t.Fatalf("example shortcut key = %q", opened)
	}
	tt.SetDark(true)
	tt.SetSize(960, 640)
	tt.Frame()
	if !tt.HasText("全部密钥") || !tt.HasText("生产密钥") {
		t.Fatalf("dark/minimum view lost content: %q", tt.Texts())
	}
	rect, ok := tt.Find("全部密钥")
	if !ok || rect.X < 0 || rect.X+rect.W > 960 {
		t.Fatalf("minimum layout overflowed: rect=%+v ok=%v", rect, ok)
	}
	if !tt.Focused("调用示例") {
		t.Fatal("native row action did not retain keyboard focus")
	}
}

func TestCreateDialogFitsMinimumWindowAndScrollsToGroups(t *testing.T) {
	state := State{Create: FormState{Open: true, Draft: domainapikey.Draft{
		Name: "生产", GroupsReady: true,
	}}}
	model := Model{GroupReady: true, GroupHasData: true, Groups: b4TestGroups()}
	tt := ui.NewTester(func(c *ui.Context) {
		Build(c, model, &state, "", Actions{}, b4TestNow(), b4TestNow().Location())
	}, 960, 640)
	tt.SetDark(true)
	tt.Frame()
	submit, ok := tt.AccessByRole(ui.RoleButton, "创建")
	if !ok || submit.Bounds.Y < 0 || submit.Bounds.Y+submit.Bounds.H > 640 || submit.Bounds.X+submit.Bounds.W > 960 {
		t.Fatalf("create action outside minimum window: %+v", submit)
	}
	if _, ok := tt.AccessByRole(ui.RoleTextField, "名称"); !ok {
		t.Fatal("minimum dialog lost native name field")
	}
	if !tt.HasText("有效精度最多 4 位") {
		t.Fatalf("stored credit precision hint missing: %q", tt.Texts())
	}
	tt.Scroll(600, 430, 0, 520)
	tt.Frame()
	group, ok := tt.Find("优选线路")
	if !ok || group.Y < 0 || group.Y+group.H > 640 {
		t.Fatalf("minimum dialog could not scroll to groups: rect=%+v texts=%q", group, tt.Texts())
	}
}

func TestEditClearAllRequiresVisibleConfirmation(t *testing.T) {
	state := State{Edit: EditForm(b4TestKey(), true, b4TestNow().Location())}
	confirmed := 0
	actions := Actions{
		SubmitEdit:         func() { state.ClearGroupsOpen = true },
		ConfirmClearGroups: func() { confirmed++ },
	}
	model := Model{GroupReady: true, GroupHasData: true, Groups: b4TestGroups()}
	tt := ui.NewTester(func(c *ui.Context) {
		Build(c, model, &state, "", actions, b4TestNow(), b4TestNow().Location())
	}, 960, 640)
	tt.Frame()
	_ = tt.Click("清空授权")
	tt.Frame()
	_ = tt.Click("保存")
	tt.Frame()
	if !tt.HasText("撤销全部授权确认") || !tt.HasText("确认撤销全部授权") || !tt.HasText("保存后该密钥将不能调用任何模型") {
		t.Fatalf("clear-all confirmation missing: %q", tt.Texts())
	}
	_ = tt.Click("确认撤销全部授权")
	if confirmed != 1 {
		t.Fatalf("confirmed actions = %d, want 1", confirmed)
	}
}

func TestExamplesUsePlaceholderForBothProtocolsAndCopyExplicitly(t *testing.T) {
	state := State{Examples: ExamplesState{Open: true, Protocol: ExampleAnthropic, Language: "Python"}}
	copied := ""
	actions := Actions{CopyText: func(text string) { copied = text }}
	tt := ui.NewTester(func(c *ui.Context) {
		Build(c, Model{}, &state, "", actions, b4TestNow(), b4TestNow().Location())
	}, 960, 640)
	tt.Frame()
	for _, text := range []string{"调用示例（演示）", "不会替您发送请求"} {
		if !tt.HasText(text) {
			t.Fatalf("missing %q: %q", text, tt.Texts())
		}
	}
	codeAccess, ok := tt.AccessByRole(ui.RoleTextField, "调用示例代码")
	if !ok || !strings.Contains(codeAccess.Value, "YOUR_API_KEY") || !strings.Contains(codeAccess.Value, "x-api-key") || !strings.Contains(codeAccess.Value, "anthropic-version") {
		t.Fatalf("Anthropic example value mismatch: %+v", codeAccess)
	}
	if strings.Contains(state.Examples.ExampleCode(), "fk-") || strings.Contains(copied, "fk-") {
		t.Fatal("example must not contain a key-shaped secret")
	}
	_ = tt.Click("复制")
	if copied == "" || !strings.Contains(copied, "YOUR_API_KEY") {
		t.Fatalf("explicit copy did not copy placeholder example: %q", copied)
	}
	state.Examples.Protocol = ExampleOpenAI
	state.Examples.Language = "TypeScript"
	tt.Frame()
	if !strings.Contains(state.Examples.ExampleCode(), "Authorization: 'Bearer YOUR_API_KEY'") {
		t.Fatalf("OpenAI TypeScript example missing: %s", state.Examples.ExampleCode())
	}
}

func TestSecretDialogShowsOnceAndConfirmationsExplainConsequences(t *testing.T) {
	secret := "fk-DEMO-ONLY-NOT-A-REAL-KEY"
	state := State{SecretOpen: true}
	copied, closed := "", 0
	actions := Actions{CopySecret: func() { copied = secret }, CloseSecret: func() { closed++ }}
	tt := ui.NewTester(func(c *ui.Context) {
		Build(c, Model{}, &state, secret, actions, b4TestNow(), b4TestNow().Location())
	}, 960, 640)
	tt.Frame()
	secretAccess, ok := tt.AccessByRole(ui.RoleTextField, "API Key 明文")
	if !ok || secretAccess.Value != secret || !tt.HasText("明文只显示这一次") {
		t.Fatalf("one-time secret dialog incomplete: access=%+v texts=%q", secretAccess, tt.Texts())
	}
	_ = tt.Click("复制")
	if copied != secret {
		t.Fatal("secret copy was not explicit")
	}
	_ = tt.Click("我已保存，关闭")
	if closed != 1 {
		t.Fatalf("close actions = %d", closed)
	}
	state.SecretOpen = false
	state.Confirm = ConfirmState{Open: true, Kind: ConfirmDelete, KeyID: "key-1", Name: "生产密钥"}
	tt.Frame()
	for _, text := range []string{"永久移除密钥", "未结算预留时网关会拒绝", "取消", "确认删除"} {
		if !tt.HasText(text) {
			t.Fatalf("delete confirmation missing %q: %q", text, tt.Texts())
		}
	}
	state.Confirm.Kind = ConfirmRevoke
	tt.Frame()
	if !tt.HasText("无法恢复为可用状态") || !tt.HasText("确认撤销") {
		t.Fatalf("revoke confirmation missing consequences: %q", tt.Texts())
	}
}
