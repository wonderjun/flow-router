// Package agentsync 是 Agent 同步的纯视图投影。配置 IO 只由 app 层
// 经 ports.AgentTarget 在后台执行。
package agentsync

import (
	"time"

	"github.com/egoist/mygo/ui"

	"flow-router/internal/domain/apikey"
	"flow-router/internal/domain/catalog"
	"flow-router/internal/ports"
)

// Busy 是页面本地 IO 阶段；Applying 在离页期间仍保留写入门。
type Busy string

const (
	BusyNone         Busy = ""
	BusyLoading      Busy = "loading"
	BusyInspecting   Busy = "inspecting"
	BusyPlanning     Busy = "planning"
	BusyApplying     Busy = "applying"
	BusySavingSecret Busy = "saving-secret"
)

// State 只保存主线程控件状态与选择，不保存 context、取消函数、IO 结果或密钥明文。
type State struct {
	Scroll      ui.ScrollState
	KeyID       string
	Agents      []int // 选中目标下标：0=jushu，1=workbuddy，2=codex；升序去重
	Overwrite   map[int]bool
	ModelIDs    []string
	Models      ui.ListState
	ConfirmOpen bool
	PreviewOpen bool // 配置原文预览弹窗开关；原文只来自 Model.Targets[*].Preview.Files，不入 State
}

// Record 是本会话内存中的安全摘要；永不包含配置原文或密钥明文。
type Record struct {
	At         time.Time
	KeyID      string
	Agent      string
	Path       string
	BackupPath string
	Added      int
	Updated    int
	Removed    int
}

// Target 是单个选中目标 Agent 的只读投影，包含其检查、预览、覆盖与写入结果。
type Target struct {
	Agent            int
	Kind             string
	Path             string
	Known, Exists    bool
	InspectLoading   bool
	InspectErr       error
	Preview          *ports.AgentPreview
	OverwriteAllowed bool
	Err, Skipped     string
	Result           *ports.AgentSyncResult
}

// Model 是 Build 的只读投影。Key 仅含网关元数据；Target 含差异摘要与将写入文件
// 的原文（明文仅出现在 Preview.Files[].Content）。
type Model struct {
	DataLoading bool
	DataReady   bool
	DataErr     error
	Keys        []apikey.Key
	Models      []catalog.Model
	Key         *apikey.Key
	KeyInvalid  string

	Targets       []Target
	RequestValid  bool
	RequestHint   string
	SecretMissing bool // 选中 Key 的明文已知不在本机保险库
	OperationErr  string
	Notice        string
	Busy          Busy
	Applying      bool
	CanPlan       bool
	CanApply      bool
	History       []Record
}

// Actions 是主线程动作表；视图不得直接访问任何端口。
type Actions struct {
	Refresh        func()
	Retry          func()
	SelectKey      func(keyID string)
	ToggleModel    func(modelID string, selected bool)
	SetAllModels   func(selected bool)
	SelectAgent    func(agent int, selected bool)
	Plan           func()
	ShowPreview    func()
	ClosePreview   func()
	AllowOverwrite func(agent int, allowed bool)
	AskApply       func()
	ConfirmApply   func()
	CancelApply    func()
	SaveSecret     func(plaintext string)
}

// PreviewEmpty 表示没有可提交的差异；空 Plan 不产生写入入口。
func PreviewEmpty(p *ports.AgentPreview) bool {
	return p == nil || p.Revision == "" ||
		(len(p.Added)+len(p.Updated)+len(p.Removed)+len(p.Conflicts) == 0 && !p.AvailableModelsChanged)
}
