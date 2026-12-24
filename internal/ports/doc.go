// Package ports 是端口层：app / views 所依赖的外部能力接口（网关 API
// 客户端、凭据存储、Agent 同步通道等）在此以 Go interface 声明，
// 具体实现在 internal/adapter。
//
// 端口是依赖倒置的缝：上层只认接口，接口签名以 domain 类型为公共语言。
// 依赖规则（internal/archtest 强制）：只允许 import 标准库与
// internal/domain；禁止 import mygo、internal/views、internal/app 与
// internal/adapter。接口的装配（谁实现谁）只发生在模块根的 main.go。
package ports
