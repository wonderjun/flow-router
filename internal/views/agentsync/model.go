// Package agentsync 是 Agent 同步的纯视图投影。页面是「API Key + 模型多选」
// 卡片加每行一个开关的 Agent 列表；配置 IO 只由 app 层经 ports.AgentTarget
// 在后台执行，开关状态由 app 层的连接记录端口持久化。
package agentsync

import (
	"github.com/egoist/mygo/ui"

	"flow-router/internal/domain/apikey"
	"flow-router/internal/domain/catalog"
)

// Busy 是页面本地 IO 阶段；写入与 Inspect 共用全局单任务接缝。
type Busy string

const (
	BusyNone         Busy = ""
	BusyLoading      Busy = "loading"
	BusyInspecting   Busy = "inspecting"
	BusyApplying     Busy = "applying"
	BusySavingSecret Busy = "saving-secret"
)

// State 只保存主线程控件状态与选择，不保存 context、取消函数、IO 结果、
// 开关状态或密钥明文；开关状态由连接记录推导，投影在 Model.Targets 里。
type State struct {
	Scroll   ui.ScrollState
	KeyID    string
	ModelIDs []string
	Models   ui.ListState
}

// WriteResult 是一次开关写入的只读摘要（不含密钥明文与配置原文）。
// On 为 true 表示打开写入，false 表示关闭移除；Applied 为 false 表示
// 目标已无差异，未触碰文件。
type WriteResult struct {
	On, Applied      bool
	Path, BackupPath string
	Added, Updated   int
	Removed          int
}

// Target 是单个 Agent 行的只读投影：检查状态、开关、行内错误/冲突与写入结果。
type Target struct {
	Agent            int
	Kind             string
	Path             string
	Known, Exists    bool
	InspectLoading   bool
	InspectErr       error
	Connected        bool
	ConnectedModels  int      // 连接记录中的模型数
	ConnectedPath    string   // 连接记录中的最近写入路径
	Writing          bool     // 该行有在途写入（或全部开关互斥禁用期）
	WritingOn        bool     // 在途写入的目标方向
	Conflicts        []string // 未托管冲突项（须显式勾选覆盖）
	OverwriteAllowed bool
	Err              string // 行内红字：前置拒绝 / 写入失败 / 持久化失败
	Result           *WriteResult
}

// Model 是 Build 的只读投影。Key 仅含网关元数据。
type Model struct {
	DataLoading bool
	DataReady   bool
	DataErr     error
	Keys        []apikey.Key
	Models      []catalog.Model
	Key         *apikey.Key
	KeyInvalid  string

	Targets       []Target
	RequestValid  bool   // 密钥有效、数据就绪（模型数量另行在开关动作里校验）
	RequestHint   string // 密钥/授权/就绪性提示；SecretMissing 时由补录控件替代
	SecretMissing bool   // 选中 Key 的明文已知不在本机保险库
	OperationErr  string
	Notice        string
	Busy          Busy
	// Wired 为 false 表示连接记录端口未装配：全部开关禁用。
	Wired bool
}

// Actions 是主线程动作表；视图不得直接访问任何端口。
type Actions struct {
	Refresh        func()
	Retry          func()
	SelectKey      func(keyID string)
	ToggleModel    func(modelID string, selected bool)
	SetAllModels   func(selected bool)
	ToggleAgent    func(agent int, on bool)
	AllowOverwrite func(agent int, allowed bool)
	SaveSecret     func(plaintext string)
}
