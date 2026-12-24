package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo"

	"flow-router/internal/adapter/fake"
	"flow-router/internal/adapter/memstore"
	"flow-router/internal/app"
	"flow-router/internal/domain/catalog"
	"flow-router/internal/ports"
)

func TestResolveRuntimeConfigDefaultsToLive(t *testing.T) {
	config, err := resolveRuntimeConfig(func(string) string { return "" })
	if err != nil {
		t.Fatal(err)
	}
	if config.mode != liveMode || config.origin != "https://api.wangjun.fun" {
		t.Fatalf("default config = %+v", config)
	}
	if config.namespace != "a0333f3c6dad9e984da598b4f8b27b50bcbd5175b49d78376888929929a50dcf" {
		t.Fatalf("default namespace = %q", config.namespace)
	}
	if config.apiBase != config.origin {
		t.Fatalf("API base = %q, origin = %q", config.apiBase, config.origin)
	}
}

func TestResolveRuntimeConfigModesAndOrigins(t *testing.T) {
	for _, tc := range []struct {
		name       string
		mode       string
		origin     string
		wantMode   runtimeMode
		wantOrigin string
	}{
		{name: "explicit-live", mode: "live", wantMode: liveMode, wantOrigin: "https://api.wangjun.fun"},
		{name: "explicit-demo", mode: "demo", wantMode: demoMode, wantOrigin: "https://api.wangjun.fun"},
		{name: "trimmed-values", mode: " demo ", origin: " https://Example.COM:8443/ ", wantMode: demoMode, wantOrigin: "https://example.com:8443"},
		{name: "localhost", mode: "live", origin: "http://localhost:8080", wantMode: liveMode, wantOrigin: "http://localhost:8080"},
		{name: "ipv4-loopback", mode: "live", origin: "http://127.0.0.1:3000/", wantMode: liveMode, wantOrigin: "http://127.0.0.1:3000"},
		{name: "ipv6-loopback", mode: "live", origin: "http://[::1]:3000", wantMode: liveMode, wantOrigin: "http://[::1]:3000"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			config, err := resolveRuntimeConfig(func(key string) string {
				if key == "FLOW_ROUTER_MODE" {
					return tc.mode
				}
				return tc.origin
			})
			if err != nil {
				t.Fatal(err)
			}
			if config.mode != tc.wantMode || config.origin != tc.wantOrigin || config.apiBase != tc.wantOrigin {
				t.Fatalf("config = %+v", config)
			}
			if len(config.namespace) != 64 {
				t.Fatalf("namespace is not a SHA-256 identifier: %q", config.namespace)
			}
		})
	}
}

func TestResolveRuntimeConfigCanonicalizesNamespaceOrigin(t *testing.T) {
	first, err := resolveRuntimeConfig(func(key string) string {
		if key == "FLOW_ROUTER_ORIGIN" {
			return "https://Example.COM/"
		}
		return ""
	})
	if err != nil {
		t.Fatal(err)
	}
	second, err := resolveRuntimeConfig(func(key string) string {
		if key == "FLOW_ROUTER_ORIGIN" {
			return "https://example.com"
		}
		return ""
	})
	if err != nil {
		t.Fatal(err)
	}
	other, err := resolveRuntimeConfig(func(key string) string {
		if key == "FLOW_ROUTER_ORIGIN" {
			return "https://example.com:8443"
		}
		return ""
	})
	if err != nil {
		t.Fatal(err)
	}
	if first.namespace != second.namespace {
		t.Fatal("equivalent origins produced different namespaces")
	}
	if first.namespace == other.namespace {
		t.Fatal("different origins reused a namespace")
	}
}

func TestResolveRuntimeConfigRejectsInvalidModeAndOrigin(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mode   string
		origin string
	}{
		{name: "unknown-mode", mode: "production", origin: "https://example.com"},
		{name: "case-sensitive-mode", mode: "DEMO", origin: "https://example.com"},
		{name: "remote-http", mode: "live", origin: "http://example.com"},
		{name: "demo-remote-http", mode: "demo", origin: "http://example.com"},
		{name: "lookalike-localhost", mode: "live", origin: "http://localhost.example.com"},
		{name: "ftp", mode: "live", origin: "ftp://example.com"},
		{name: "path", mode: "live", origin: "https://example.com/api"},
		{name: "query", mode: "live", origin: "https://example.com?x=1"},
		{name: "empty-query", mode: "live", origin: "https://example.com?"},
		{name: "fragment", mode: "live", origin: "https://example.com#fragment"},
		{name: "empty-fragment", mode: "live", origin: "https://example.com#"},
		{name: "credentials", mode: "live", origin: "https://user:pass@example.com"},
		{name: "relative", mode: "live", origin: "example.com"},
		{name: "opaque", mode: "live", origin: "https:example.com"},
		{name: "missing-host", mode: "live", origin: "https:///path"},
		{name: "invalid-port", mode: "live", origin: "https://example.com:bad"},
		{name: "out-of-range-port", mode: "live", origin: "https://example.com:65536"},
		{name: "empty-port", mode: "live", origin: "https://example.com:"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := resolveRuntimeConfig(func(key string) string {
				if key == "FLOW_ROUTER_MODE" {
					return tc.mode
				}
				return tc.origin
			}); err == nil {
				t.Fatal("invalid runtime config accepted")
			}
		})
	}
}

func TestComposeRuntimeDemoUsesOnlyFakeAndMemory(t *testing.T) {
	config := runtimeConfig{mode: demoMode, origin: "https://api.wangjun.fun", apiBase: "https://api.wangjun.fun"}
	rt, err := composeRuntime(config, runtimeFactories{
		liveGateway: func(string) (app.Deps, error) {
			t.Fatal("demo invoked live gateway factory")
			return app.Deps{}, nil
		},
		liveTokens: func(string) (app.Deps, error) {
			t.Fatal("demo invoked live token factory")
			return app.Deps{}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := rt.Gateway.(*fake.Gateway); !ok {
		t.Fatalf("demo gateway = %T", rt.Gateway)
	}
	if _, ok := rt.Tokens.(*memstore.Store); !ok {
		t.Fatalf("demo tokens = %T", rt.Tokens)
	}
	if _, ok := rt.KeyVault.(*memstore.Vault); !ok {
		t.Fatalf("demo key vault = %T", rt.KeyVault)
	}
	if !rt.Demo || rt.APIBase != "" {
		t.Fatalf("demo runtime = %+v", rt)
	}
}

func TestComposeRuntimeLiveUsesConfiguredOriginAndNamespace(t *testing.T) {
	gateway := fake.New()
	tokens := &memstore.Store{}
	vault := &memstore.Vault{}
	config := runtimeConfig{
		mode:      liveMode,
		origin:    "https://gateway.example",
		namespace: "origin-namespace",
		apiBase:   "https://gateway.example",
	}
	var gatewayCalls, tokenCalls int
	rt, err := composeRuntime(config, runtimeFactories{
		liveGateway: func(origin string) (app.Deps, error) {
			gatewayCalls++
			if origin != config.origin {
				t.Fatalf("gateway origin = %q", origin)
			}
			return app.Deps{Gateway: gateway}, nil
		},
		liveTokens: func(namespace string) (app.Deps, error) {
			tokenCalls++
			if namespace != config.namespace {
				t.Fatalf("token namespace = %q", namespace)
			}
			return app.Deps{Tokens: tokens, KeyVault: vault}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if gatewayCalls != 1 || tokenCalls != 1 || rt.Gateway != gateway || rt.Tokens != tokens || rt.KeyVault != vault {
		t.Fatalf("live composition calls=%d/%d runtime=%+v", gatewayCalls, tokenCalls, rt)
	}
	if rt.Demo || rt.APIBase != config.origin {
		t.Fatalf("live runtime = %+v", rt)
	}
}

func TestComposeRuntimePropagatesFactoryFailures(t *testing.T) {
	config := runtimeConfig{mode: liveMode, origin: "https://gateway.example", namespace: "namespace"}
	wantErr := errors.New("factory failed")
	for _, tc := range []struct {
		name       string
		gatewayErr error
		tokensErr  error
	}{
		{name: "gateway", gatewayErr: wantErr},
		{name: "tokens", tokensErr: wantErr},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tokenCalls := 0
			_, err := composeRuntime(config, runtimeFactories{
				liveGateway: func(string) (app.Deps, error) {
					return app.Deps{Gateway: fake.New()}, tc.gatewayErr
				},
				liveTokens: func(string) (app.Deps, error) {
					tokenCalls++
					return app.Deps{Tokens: &memstore.Store{}}, tc.tokensErr
				},
			})
			if !errors.Is(err, wantErr) {
				t.Fatalf("error = %v", err)
			}
			if tc.gatewayErr != nil && tokenCalls != 0 {
				t.Fatal("token factory ran after gateway failure")
			}
		})
	}
}

// TestConfigureAppLanguage 锁定装配语言口径：应用声明自己是简体中文应用，
// 让 MyGo 控件、菜单与日历使用 zh-Hans；不得改用以持久化用户偏好的
// SetLocale（本文件静态保证 main.go 不出现该调用）。
func TestConfigureAppLanguage(t *testing.T) {
	configureAppLanguage()
	langs := mygo.App.Languages()
	if len(langs) == 0 || langs[0] != "zh-Hans" {
		t.Fatalf("应用语言 = %v, want 首个为 zh-Hans", langs)
	}
	src, err := os.ReadFile("main.go")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(src), "SetLocale(") {
		t.Fatal("main.go 不得调用会持久化用户偏好的 SetLocale")
	}
}

func TestNewAgentTargetDemoUsesIsolatedAgentHomeAndFakeOrigin(t *testing.T) {
	userData := t.TempDir()
	liveHome := t.TempDir()
	liveCalled := false
	userDataFn := func() (string, error) { return userData, nil }
	liveHomeFn := func() (string, error) { liveCalled = true; return liveHome, nil }

	config, err := resolveRuntimeConfig(func(key string) string {
		if key == "FLOW_ROUTER_MODE" {
			return "demo"
		}
		return ""
	})
	if err != nil {
		t.Fatal(err)
	}
	target := newAgentTarget(config, userDataFn, liveHomeFn)
	agents := []ports.AgentKind{ports.AgentJushu, ports.AgentWorkbuddy, ports.AgentCodex}
	for _, kind := range agents {
		st, err := target.Inspect(context.Background(), ports.AgentLocation{UserID: "u1", Agent: kind})
		if err != nil || st.Exists || !strings.HasPrefix(st.Path, filepath.Join(userData, "agent-home")+string(filepath.Separator)) {
			t.Fatalf("demo Inspect escaped agent-home: %+v %v", st, err)
		}
	}
	if _, err := target.Plan(context.Background(), ports.AgentSyncRequest{
		Location: ports.AgentLocation{UserID: "u1", Agent: ports.AgentJushu}, KeyID: "k", APIKey: "demo-secret-plain",
		Models: []catalog.Model{{ModelKey: "m1", ModelName: "M1"}},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(userData, "agent-home")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("read-only demo calls created agent-home: %v", err)
	}

	const secret = "demo-secret-plain"
	for _, kind := range agents {
		req := ports.AgentSyncRequest{
			Location: ports.AgentLocation{UserID: "u1", Agent: kind}, KeyID: "k", APIKey: secret,
			Models: []catalog.Model{{ModelKey: "m1", ModelName: "M1", ContextWindow: 1000, MaxOutputTokens: 200}},
		}
		preview, err := target.Plan(context.Background(), req)
		if err != nil {
			t.Fatal(err)
		}
		res, err := target.Apply(context.Background(), req, preview.Revision, false)
		if err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(res.Path)
		if err != nil || !strings.Contains(string(data), demoAgentGatewayOrigin) {
			t.Fatalf("demo config missing fake origin for %s", kind)
		}
		stateData, err := os.ReadFile(filepath.Join(userData, "agentcfg", string(kind), "state.json"))
		if err != nil || strings.Contains(string(stateData), secret) {
			t.Fatalf("demo state missing or leaked plaintext for %s", kind)
		}
	}
	entries, err := os.ReadDir(liveHome)
	if err != nil || len(entries) != 0 || liveCalled {
		t.Fatal("demo touched live home directory")
	}
}

func TestNewAgentTargetLiveUsesInjectedHomeAndGatewayOrigin(t *testing.T) {
	liveHome := t.TempDir()
	userData := t.TempDir()
	origin := "https://gateway.example.test"
	target := newAgentTarget(
		runtimeConfig{mode: liveMode, origin: origin},
		func() (string, error) { return userData, nil },
		func() (string, error) { return liveHome, nil },
	)
	req := ports.AgentSyncRequest{
		Location: ports.AgentLocation{UserID: "u1", Agent: ports.AgentCodex}, KeyID: "k", APIKey: "live-secret-plain",
		Models: []catalog.Model{{ModelKey: "m-live", ModelName: "Live"}},
	}
	preview, err := target.Plan(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	res, err := target.Apply(context.Background(), req, preview.Revision, false)
	if err != nil {
		t.Fatal(err)
	}
	wantPath := filepath.Join(liveHome, ".codex", "config.toml")
	if res.Path != wantPath {
		t.Fatalf("live target path = %q, want %q", res.Path, wantPath)
	}
	data, err := os.ReadFile(wantPath)
	if err != nil || !strings.Contains(string(data), `base_url = "`+origin+`/v1"`) {
		t.Fatal("live codex base_url did not derive from gateway origin")
	}
	if _, err := os.Stat(filepath.Join(userData, "agentcfg", "codex", "state.json")); err != nil {
		t.Fatal("live state not written under app data stateDir")
	}
}
