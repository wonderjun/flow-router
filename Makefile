# flow-router 的开发命令。MyGo 是纯 Go 工具链：无需 Bun/Node，无 cgo。

.PHONY: dev build test vet fmt ci race

# 开发：显式使用 fake + memstore，改 .go 后自动重建重启。
dev:
	FLOW_ROUTER_MODE=demo go tool mygo dev

# 打包：产出 build/<os>-<arch>/ 下的安装包。
# macOS 优先用本机 Apple Development 身份签名：adhoc 签名每次构建 cdhash 都变，
# 钥匙串会把新包当成另一个 App 重新询问「始终允许」；无可用身份时回退 adhoc。
# 本地无公证凭据，追加 -skip-notarize 跳过公证；CI 不加此参数（由 workflow 直接调用 mygo build）。
# MyGo 以真实身份签名时带 --timestamp，codesign 要向 Apple 时间戳服务器取回时间戳，
# 本机网络到它间歇性超时会让签名失败；scripts/codesign-retry 前置到 PATH，只重试这类失败。
SIGN_IDENTITY ?= $(shell security find-identity -v -p codesigning 2>/dev/null | grep -E -o '"(Apple Development|Mac Developer)[^"]*"' | head -1 | tr -d '"')
build:
	PATH="$(CURDIR)/scripts/codesign-retry:$$PATH" go tool mygo build $(if $(SIGN_IDENTITY),-sign "$(SIGN_IDENTITY)") -skip-notarize

# 测试：视图测试与 archtest 门禁都在 go test 里跑。
test:
	CGO_ENABLED=0 go test ./...

# 静态检查：go vet 常规检查 + mygo vet（构建期值入状态、goroutine 捕获）。
vet:
	go vet ./...
	go tool mygo vet .

# 格式检查：有任何未 gofmt 的文件即失败。
fmt:
	@out=$$(gofmt -l .); if [ -n "$$out" ]; then \
		echo "以下文件未通过 gofmt:"; echo "$$out"; exit 1; \
	fi

# 竞态检查：race 需要 cgo；与 ci 分离，不改变 ci 的既有语义。
race:
	CGO_ENABLED=1 go test -race ./...

# CI 入口：格式 + 静态检查 + 测试。
ci: fmt vet test
