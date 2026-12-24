// Package adapter 是适配层：ports 接口的具体实现（HTTP 客户端、本地
// 存储、系统服务封装等），把外部世界翻译成 domain 类型。
//
// 依赖规则（internal/archtest 强制）：只允许 import 标准库、
// internal/domain、internal/ports 与 github.com/egoist/mygo；禁止 import
// internal/views 与 internal/app —— 适配层不得反向依赖任何上层。
// 本包自身不被 internal 其它层 import；装配只发生在模块根的 main.go。
package adapter
