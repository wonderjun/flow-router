// Package apikeys 是 API Key 管理视图：元数据列表、创建/编辑、一次性明文、
// 调用示例与破坏性操作确认。所有 IO 均由 app 层 Actions 回调执行。
package apikeys

import (
	"time"

	"github.com/egoist/mygo/ui"

	domainapikey "flow-router/internal/domain/apikey"
	"flow-router/internal/domain/catalog"
	"flow-router/internal/views/kit"
)

// MutationKind 是页面写操作类别；Busy 期间禁止重复提交和同类动作。
type MutationKind string

const (
	MutationNone     MutationKind = ""
	MutationCreate   MutationKind = "create"
	MutationUpdate   MutationKind = "update"
	MutationRevoke   MutationKind = "revoke"
	MutationDelete   MutationKind = "delete"
	ConfirmRevoke    MutationKind = "revoke"
	ConfirmDelete    MutationKind = "delete"
	ExampleOpenAI                 = "openai"
	ExampleAnthropic              = "anthropic"
)

// Model 是页面的只读投影，不含明文和 IO 能力。
type Model struct {
	Keys         []domainapikey.Key
	Groups       []catalog.Group
	KeyLoading   bool
	KeyReady     bool
	KeyHasData   bool
	KeyErr       error
	GroupLoading bool
	GroupReady   bool
	GroupHasData bool
	GroupErr     error
	Busy         MutationKind
	BusyKeyID    string
}

// FormState 是创建/编辑各自独立的草稿、错误和对话框开关。
type FormState struct {
	Open        bool
	Touched     bool
	ServerError string
	Draft       domainapikey.Draft
	Scroll      ui.ScrollState
}

// ConfirmState 是撤销/删除确认；失败后保持打开，用户可主动再次尝试。
type ConfirmState struct {
	Open   bool
	Kind   MutationKind
	KeyID  string
	Name   string
	Err    error
	Notice string
}

// ExamplesState 是元数据示例对话框；只使用固定占位符，不接收明文。
type ExamplesState struct {
	Open     bool
	KeyID    string
	APIBase  string
	Protocol string
	Language string
	// Toast 示例代码复制结果（Toast 弹出）。
	Toast kit.ToastState
}

// State 由 App 持有并在登出/会话失效时整体重置。
type State struct {
	Rows            ui.ListState
	Scroll          ui.ScrollState
	Create          FormState
	Edit            FormState
	Confirm         ConfirmState
	ClearGroupsOpen bool
	Examples        ExamplesState
	SecretOpen      bool
	// Toast 「密钥已更新 / 已撤销 / 已删除 / 已复制」等一次性提示（Toast 弹出）；
	// 错误与警告仍经 Alert / 表单错误常驻显示。
	Toast kit.ToastState
}

// Actions 是主线程动作回调。复制文本由 app 层经 System 端口异步执行。
type Actions struct {
	Refresh            func()
	RetryKeys          func()
	RetryGroups        func()
	OpenCreate         func()
	CloseCreate        func()
	SubmitCreate       func()
	OpenEdit           func(keyID string)
	CloseEdit          func()
	SubmitEdit         func()
	AskRevoke          func(keyID string)
	AskDelete          func(keyID string)
	ConfirmAction      func()
	CancelConfirm      func()
	ConfirmClearGroups func()
	CancelClearGroups  func()
	Sync               func(keyID string)
	OpenExamples       func(keyID string)
	CloseExamples      func()
	CopyText           func(text string)
	CopySecret         func()
	CloseSecret        func()
}

// CreateForm 用目录就绪状态初始化创建草稿；默认不选，强制用户明确授权。
func CreateForm(groupsReady bool) FormState {
	return FormState{Open: true, Draft: domainapikey.Draft{GroupsReady: groupsReady}}
}

// EditForm 从元数据初始化编辑草稿；目录就绪后才允许修改授权。
func EditForm(key domainapikey.Key, groupsReady bool, loc *time.Location) FormState {
	d := domainapikey.DraftFromKey(key, loc)
	d.GroupsReady = groupsReady
	return FormState{Open: true, Draft: d}
}

// Submitting 报告指定对话框是否正在保存。
func (m Model) Submitting(kind MutationKind) bool { return m.Busy == kind }

// ExampleCode 返回当前协议/语言的演示代码。
func (s ExamplesState) ExampleCode() string {
	apiBase := s.APIBase
	if apiBase == "" {
		apiBase = domainapikey.DefaultAPIBase
	}
	example := domainapikey.BuildExamplesAtBase(domainapikey.Protocol(s.Protocol), "YOUR_API_KEY", apiBase)
	switch s.Language {
	case "Python":
		return example.Python
	case "TypeScript":
		return example.TypeScript
	case "JavaScript":
		return example.JavaScript
	default:
		return example.Curl
	}
}

// ExpiryHint 解释到期日包含本地当天；默认到期显示为长期有效。
func ExpiryHint(t time.Time, loc *time.Location) string {
	if t.IsZero() {
		return "未设置"
	}
	if loc != nil {
		t = t.In(loc)
	}
	if t.Equal(domainapikey.DefaultExpireAt) {
		return "长期有效（2099-12-01）"
	}
	return t.Format("2006-01-02 15:04") + "（本地时间，含当天）"
}
