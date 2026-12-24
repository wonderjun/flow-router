package app

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

// TestAuthViewThemeDerivation 品牌主题在深浅色下都能稳定派生：登录卡在
// 深浅色切换后重建不崩、文案齐全。
func TestAuthViewThemeDerivation(t *testing.T) {
	h := newHarness(t)
	h.goAnonymous()
	if !h.tt.HasText("Flow Router") || !h.tt.HasText("登录 Flow 会员") {
		t.Fatalf("登录卡文案缺失, texts %q", h.tt.Texts())
	}
	// 切深色再补几帧：品牌主题在暗色下的派生路径必须同样稳定。
	h.tt.SetDark(true)
	h.tt.Frame()
	if !h.tt.HasText("登录 Flow 会员") {
		t.Errorf("深色模式下登录卡文案缺失, texts %q", h.tt.Texts())
	}
}

// TestShellThemeDerivation 外壳在深色模式下同样稳定重建。
func TestShellThemeDerivation(t *testing.T) {
	h := newHarness(t)
	h.startAuthenticated()
	h.tt.SetDark(true)
	h.tt.Frame()
	if !h.tt.HasText("总览") {
		t.Errorf("深色外壳文案缺失, texts %q", h.tt.Texts())
	}
	if !h.tt.HasText("账号菜单") {
		t.Errorf("深色外壳缺侧边栏, texts %q", h.tt.Texts())
	}
}

// TestDemoBannerShownInDemoMode 演示模式在外壳顶部显示演示数据提示。
func TestDemoBannerShownInDemoMode(t *testing.T) {
	h := newHarness(t)
	h.startAuthenticated()
	if !h.tt.HasText("演示数据") {
		t.Fatalf("演示模式应显示演示提示, texts %q", h.tt.Texts())
	}
}

// TestDemoHintShownOnAuthCard 演示模式登录/注册卡显示演示账号提示，且不再有
// 页脚说明文字。
func TestDemoHintShownOnAuthCard(t *testing.T) {
	h := newHarness(t)
	h.goAnonymous()
	if !h.tt.HasText("演示模式") || !h.tt.HasText("demo / demo123") {
		t.Fatalf("登录卡应带演示账号提示, texts %q", h.tt.Texts())
	}

	assertFooter := func() {
		t.Helper()
		if h.tt.HasText("凭据发送给 Flow 网关验证") || h.tt.HasText("演示账号在本机验证，不发送到网关；重启后需要重新登录。") {
			t.Fatalf("认证卡不应再带页脚说明, texts %q", h.tt.Texts())
		}
	}
	assertFooter()

	h.a.SwitchAuthMode(ModeRegisterOf())
	h.tt.Frame()
	assertFooter()
}

// 编译期引用守护（ui 在测试中直接使用）。
var _ = ui.Element{}
