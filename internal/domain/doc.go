// Package domain 是领域层：与 UI 和传输方式无关的领域模型与纯业务规则
// （如账单条目、配额换算、APIKEY 元数据）。
//
// 领域类型是各层的公共语言，ports 与 adapter 都围绕它定义。依赖规则
// （internal/archtest 强制）：只允许 import 标准库；禁止 import mygo 与
// 任何 internal 包 —— 任何对 UI 框架或外部服务的依赖都意味着分层失败。
package domain
