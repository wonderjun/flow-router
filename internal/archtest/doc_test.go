// Package archtest 是 flow-router 的架构门禁：用 go/parser 扫描 import
// 依赖与文件体量，从第一批起就强制执行分层规则。
//
// 本包只含 _test.go：规则表与扫描器放在测试文件里，随 go test ./...
// 与 make ci 一并执行；无第三方依赖，仅标准库。
package archtest
