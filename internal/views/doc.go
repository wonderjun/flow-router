// Package views 是视图层：按业务模块拆分的 UI 构建函数（总览 / 消耗账单 /
// API Key 管理 / Agent 同步 / 系统管理等），从 app 层的状态构建界面。
//
// 视图是状态的纯投影：不做网络请求与磁盘 I/O，需要外部能力时经 app 层
// 调用 ports 接口。依赖规则（internal/archtest 强制）：只允许 import
// 标准库、internal/domain、internal/ports 与 github.com/egoist/mygo/ui
// （含 ui/chart）；禁止 import internal/adapter、internal/app，以及
// os/io/net 等一切 IO 包。
package views
