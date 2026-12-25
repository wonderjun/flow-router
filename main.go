// flow-router 是 LLM 中转网关的桌面用户控制台：纯 Go + MyGo 原生 UI
// （GPU 绘制，无 webview、无 cgo），独立于 flow-desktop 与 flow-core 运行。
//
// main 是装配点，也是唯一同时认识 internal/app 与 internal/adapter 的
// 地方：这里构造适配层实现、经 ports 接口注入 App，随后开窗、绑定主线程
// 投递并发起会话恢复。分层与并发细则见 docs/architecture.md。
package main

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"log"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/egoist/mygo"
	pluginupdater "github.com/egoist/mygo/plugins/updater"
	"github.com/egoist/mygo/plugins/updater/native"
	"github.com/egoist/mygo/ui"

	// 链接 MyGo 的简体中文资源（控件、菜单与日历的内置文案）。
	_ "github.com/egoist/mygo/locales/zh-Hans"

	"flow-router/internal/adapter/agentcfg"
	"flow-router/internal/adapter/fake"
	"flow-router/internal/adapter/gatewayhttp"
	"flow-router/internal/adapter/keystore"
	"flow-router/internal/adapter/memstore"
	"flow-router/internal/adapter/system"
	"flow-router/internal/adapter/updatefeed"
	"flow-router/internal/app"
)

// configureAppLanguage 声明应用自身是简体中文应用：MyGo 的控件、菜单与
// 日历随之使用 zh-Hans。这里只声明应用语言集合，不调用 SetLocale —— 后者
// 会把语言写入用户持久偏好，本应用界面固定为简体中文，不覆盖系统语言设置。
func configureAppLanguage() {
	mygo.App.SetLanguages("zh-Hans")
}

type runtimeMode string

const (
	liveMode runtimeMode = "live"
	demoMode runtimeMode = "demo"
)

const (
	// updateGitHubRepo 签名清单发布源，须与 mygo.json 的 updates.github 一致。
	updateGitHubRepo = "wonderjun/flow-router"
	// updateGiteeRepo 国内更新镜像仓库。
	updateGiteeRepo = "wonderjun/flow-router"
)

type runtimeConfig struct {
	mode      runtimeMode
	origin    string
	namespace string
	apiBase   string
}

type runtimeFactories struct {
	liveGateway func(origin string) (app.Deps, error)
	liveTokens  func(namespace string) (app.Deps, error)
}

func main() {
	configureAppLanguage()
	config, err := resolveRuntimeConfig(os.Getenv)
	if err != nil {
		log.Fatal(err)
	}
	// MyGo 的锁在无法创建锁文件时会放行；这里只作尽力而为的单实例协调。
	if !mygo.App.RequestSingleInstanceLock() {
		return
	}
	deps, err := composeRuntime(config, runtimeFactories{
		liveGateway: func(origin string) (app.Deps, error) {
			gateway, err := gatewayhttp.New(origin)
			if err != nil {
				return app.Deps{}, err
			}
			return app.Deps{Gateway: gateway}, nil
		},
		liveTokens: func(namespace string) (app.Deps, error) {
			secrets := mygo.Secrets
			tokens, err := keystore.NewForNamespace(secrets, namespace)
			if err != nil {
				return app.Deps{}, err
			}
			return app.Deps{
				Tokens:   tokens,
				KeyVault: keystore.NewVaultForNamespace(secrets, namespace),
			}, nil
		},
	})
	if err != nil {
		log.Fatal(err)
	}
	desktop := system.New()
	deps.Version = mygo.App.Version()
	deps.System = desktop
	agentTarget := newAgentTarget(config, desktop.UserDataDir, os.UserHomeDir)
	deps.AgentTarget = agentTarget
	// 开关状态持久化与配置写入共用同一适配器对象（live ~/.flow-router/agent-sync.json；
	// demo 落在隔离 agent-home 内，天然隔离）。
	deps.AgentConnections = agentTarget

	// 更新：GitHub 为签名清单的发布源，Gitee 为国内镜像；签名校验由 MyGo 完成。
	src, err := updatefeed.NewSource(updatefeed.Options{
		Github:      updateGitHubRepo,
		Gitee:       updateGiteeRepo,
		UserDataDir: desktop.UserDataDir,
	})
	if err != nil {
		log.Fatal(err)
	}
	mygo.Updater.SetSource(src)
	mygo.Use(native.New(pluginupdater.Options{Language: "zh-Hans"}))
	deps.Updater = updatefeed.NewUpdater(src)

	// App 状态先于窗口构造：窗口的 Content 直接挂 a.view。
	a := app.New(deps)

	mygo.App.WhenReady(func() {
		win := mygo.NewWindow(mygo.WindowOptions{
			Title:     "Flow Router",
			Width:     1200,
			Height:    780,
			MinWidth:  960,
			MinHeight: 640,
			// 记住用户上次关闭时的位置与大小。
			StateKey: "main",
			// 窗口展示 MyGo 原生绘制的界面，而非网页。视图在 NewWindow
			// 返回后才首次运行，因此 win 引用在闭包内立即可用。
			Content: ui.View(a.View),
		})
		// 系统对话框以窗口为父（macOS 上呈 sheet）。
		desktop.SetWindow(win)
		// 绑定主线程投递端口并发起会话恢复。
		a.Bind(win)
		a.Start()
	})
	if err := mygo.App.Run(); err != nil {
		log.Fatal(err)
	}
}

func resolveRuntimeConfig(getenv func(string) string) (runtimeConfig, error) {
	mode := liveMode
	if raw := strings.TrimSpace(getenv("FLOW_ROUTER_MODE")); raw != "" {
		switch runtimeMode(raw) {
		case liveMode, demoMode:
			mode = runtimeMode(raw)
		default:
			return runtimeConfig{}, errors.New("FLOW_ROUTER_MODE 仅支持 live 或 demo")
		}
	}
	origin, err := normalizeOrigin(getenv("FLOW_ROUTER_ORIGIN"))
	if err != nil {
		return runtimeConfig{}, err
	}
	return runtimeConfig{
		mode:      mode,
		origin:    origin,
		namespace: fmt.Sprintf("%x", sha256.Sum256([]byte(origin))),
		apiBase:   origin,
	}, nil
}

func normalizeOrigin(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		raw = gatewayhttp.DefaultOrigin
	}
	u, err := url.Parse(raw)
	if err != nil || u.Opaque != "" || u.User != nil || u.Host == "" ||
		(u.Path != "" && u.Path != "/") || u.RawPath != "" ||
		u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || strings.Contains(raw, "#") || strings.HasSuffix(u.Host, ":") {
		return "", errors.New("FLOW_ROUTER_ORIGIN 必须是无路径、查询或凭据的根 origin")
	}
	scheme := strings.ToLower(u.Scheme)
	hostname := strings.ToLower(u.Hostname())
	if hostname == "" || (scheme != "https" && !(scheme == "http" && isLoopbackHost(hostname))) {
		return "", errors.New("FLOW_ROUTER_ORIGIN 实时网关必须使用 HTTPS；仅 localhost 回环地址允许 HTTP")
	}
	host := hostname
	if strings.Contains(hostname, ":") {
		host = "[" + hostname + "]"
	}
	if port := u.Port(); port != "" {
		n, err := strconv.Atoi(port)
		if err != nil || n < 1 || n > 65535 {
			return "", errors.New("FLOW_ROUTER_ORIGIN 端口无效")
		}
		host = net.JoinHostPort(hostname, port)
	}
	return (&url.URL{Scheme: scheme, Host: host}).String(), nil
}

func isLoopbackHost(hostname string) bool {
	return hostname == "localhost" || net.ParseIP(hostname).IsLoopback()
}

const demoAgentGatewayOrigin = "https://flow-router-demo.invalid"

func newAgentTarget(config runtimeConfig, userDataDir, liveHome func() (string, error)) *agentcfg.Target {
	if config.mode == demoMode {
		demoHome := func() (string, error) {
			dir, err := userDataDir()
			if err != nil {
				return "", err
			}
			return filepath.Join(dir, "agent-home"), nil
		}
		return agentcfg.New(demoHome, demoAgentGatewayOrigin, userDataDir)
	}
	return agentcfg.New(liveHome, config.origin, userDataDir)
}

func composeRuntime(config runtimeConfig, factories runtimeFactories) (app.Deps, error) {
	switch config.mode {
	case demoMode:
		return app.Deps{
			Gateway: fake.New(), Tokens: &memstore.Store{},
			KeyVault: &memstore.Vault{}, Demo: true,
		}, nil
	case liveMode:
		if factories.liveGateway == nil || factories.liveTokens == nil {
			return app.Deps{}, errors.New("实时运行时缺少适配器工厂")
		}
		gatewayDeps, err := factories.liveGateway(config.origin)
		if err != nil {
			return app.Deps{}, fmt.Errorf("装配实时网关: %w", err)
		}
		tokenDeps, err := factories.liveTokens(config.namespace)
		if err != nil {
			return app.Deps{}, fmt.Errorf("装配安全令牌存储: %w", err)
		}
		return app.Deps{
			Gateway:  gatewayDeps.Gateway,
			Tokens:   tokenDeps.Tokens,
			KeyVault: tokenDeps.KeyVault,
			APIBase:  config.apiBase,
		}, nil
	default:
		return app.Deps{}, errors.New("运行时模式无效")
	}
}
