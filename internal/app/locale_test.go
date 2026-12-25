package app

import (
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	// 链接 MyGo 简体中文资源：生产入口 main.go 同样 blank import 它，
	// 测试进程不会执行 main 的装配，因此这里独立登记同一 catalog。
	_ "github.com/egoist/mygo/locales/zh-Hans"
)

// TestAppLanguageIsSimplifiedChinese 锁定应用级语言口径：界面固定为简体中文，
// 应用只声明自己是中文应用（SetLanguages），绝不调用会持久化用户偏好的
// SetLocale。装配在 main.go（见 configureAppLanguage 与其自身的包测试）。
func TestAppLanguageIsSimplifiedChinese(t *testing.T) {
	mygo.App.SetLanguages("zh-Hans")
	langs := mygo.App.Languages()
	if len(langs) == 0 || langs[0] != "zh-Hans" {
		t.Fatalf("应用语言 = %v, want 首个为 zh-Hans", langs)
	}
}

// TestBillingDateInputUsesChineseCalendar 验证账单日期范围输入在中文语言与中文
// 区域下全程本地化：锚点显示无歧义斜杠日期（年在前），日历弹层的双月标题、
// 星期表头与前后月按钮全部使用简体中文。
func TestBillingDateInputUsesChineseCalendar(t *testing.T) {
	h := newB3SnapshotHarness(t, false, 1200, 780)
	h.a.navigate(RouteBilling)
	h.runAll()
	h.tt.SetLocale("zh-Hans")
	h.tt.SetRegion(mygo.Region{Locale: "zh-CN"})
	h.tt.Frame()

	field := dateInputAt(t, h.tt, 0)
	// 默认范围 2026-11-16 .. 2026-11-29：锚点是完整的起止对，年在前。
	for _, fragment := range []string{"2026/11/16", "2026/11/29"} {
		if !strings.Contains(field.Value, fragment) {
			t.Fatalf("日期范围锚点 %q 缺少 %q", field.Value, fragment)
		}
	}
	if _, err := time.Parse("1/2/2006", strings.SplitN(field.Value, " ", 2)[0]); err == nil {
		t.Fatalf("日期范围锚点 %q 仍是美式日期顺序", field.Value)
	}

	if err := h.tt.Click(field.Value); err != nil {
		t.Fatalf("无法点击日期范围输入: %v", err)
	}
	h.tt.Frame()
	// 起止同月时右历顺延一个月：双月并排为 2026年11月 与 2026年12月。
	for _, text := range []string{"2026年11月", "2026年12月", "周日", "周一", "周二", "周三", "周四", "周五", "周六", "近 7 天", "近 14 天", "近 30 天"} {
		if !h.tt.HasText(text) {
			t.Fatalf("中文日历弹层缺少 %q: %q", text, h.tt.Texts())
		}
	}
	for _, english := range []string{"November", "December", "Su", "Mo", "Tu", "We", "Th", "Fr", "Sa"} {
		if h.tt.HasText(english) {
			t.Fatalf("中文日历仍含英文 %q", english)
		}
	}
	if _, ok := h.tt.AccessByRole(ui.RoleButton, "上个月"); !ok {
		t.Fatalf("上个月按钮缺少中文可访问名称: %+v", buttonsOf(h.tt))
	}
	if _, ok := h.tt.AccessByRole(ui.RoleButton, "下个月"); !ok {
		t.Fatalf("下个月按钮缺少中文可访问名称: %+v", buttonsOf(h.tt))
	}
}

// TestBillingSubmittedQuerySummaryKeepsISODates 验证已提交查询摘要继续使用
// 无歧义的 YYYY-MM-DD，不随界面语言/区域改变。
func TestBillingSubmittedQuerySummaryKeepsISODates(t *testing.T) {
	h := newB3SnapshotHarness(t, false, 1200, 780)
	h.a.navigate(RouteBilling)
	h.runAll()
	h.tt.SetLocale("zh-Hans")
	h.tt.SetRegion(mygo.Region{Locale: "zh-CN"})
	h.tt.Frame()
	if h.a.billingPage.data.Status() != StatusReady {
		t.Fatalf("账单未就绪: %v", h.a.billingPage.data.Err())
	}
	summary := ""
	for _, text := range h.tt.Texts() {
		if strings.Contains(text, "所选日期") {
			summary = text
			break
		}
	}
	iso := regexp.MustCompile(`\b20\d\d-\d\d-\d\d\b`)
	dates := iso.FindAllString(summary, -1)
	if len(dates) != 2 {
		t.Fatalf("已提交查询摘要未含两个 ISO 日期: %q", summary)
	}
	if strings.Contains(summary, "/") {
		t.Fatalf("已提交查询摘要混入本地化斜杠日期: %q", summary)
	}
}

// TestChineseCalendarInUsRegionKeepsChineseText 验证语言与区域分离：中文语言
// 下即使区域为美式，日历文字仍是中文（日期数字顺序遵循区域本身）。
func TestChineseCalendarInUsRegionKeepsChineseText(t *testing.T) {
	h := newB3SnapshotHarness(t, false, 1200, 780)
	h.a.navigate(RouteBilling)
	h.runAll()
	h.tt.SetLocale("zh-Hans")
	h.tt.SetRegion(mygo.Region{Locale: "en-US"})
	h.tt.Frame()
	field := dateInputAt(t, h.tt, 0)
	if err := h.tt.Click(field.Value); err != nil {
		t.Fatalf("无法点击日期输入: %v", err)
	}
	h.tt.Frame()
	if !h.tt.HasText("2026年11月") || h.tt.HasText("November") {
		t.Fatalf("中文语言下日历文字未本地化: %q", h.tt.Texts())
	}
}

// dateInputAt 返回第 n 个日期输入（RolePopUpButton，值含日期分隔符）的
// 可访问信息；找不到时直接失败。
func dateInputAt(t *testing.T, tt *ui.Tester, n int) ui.AccessInfo {
	t.Helper()
	count := 0
	for _, info := range tt.AccessAll() {
		if info.Role != ui.RolePopUpButton {
			continue
		}
		// 日期输入的可访问值是所选日期（含斜杠），服务/来源下拉则没有。
		if !strings.Contains(info.Value, "/") {
			continue
		}
		if count == n {
			return info
		}
		count++
	}
	t.Fatalf("第 %d 个日期输入不存在: access=%+v", n, tt.AccessAll())
	return ui.AccessInfo{}
}

func buttonsOf(tt *ui.Tester) []string {
	var out []string
	for _, info := range tt.AccessAll() {
		if info.Role == ui.RoleButton {
			out = append(out, info.Name)
		}
	}
	return out
}
