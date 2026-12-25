package app

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"flow-router/internal/domain/apikey"
	"flow-router/internal/ports"
)

// 本文件是“界面共性优化”的先行回归：分页相对顺序、控件固有宽度、滚动
// 保留、危险操作文案、命名口径与信息精简的可见布局行为。它们与既有
// 业务流程测试互补，不改变任何业务语义。

// findY 返回文本的纵向位置；文本不存在或仍被裁剪（矩形为空）时失败。
func findY(t *testing.T, tt *ui.Tester, text string) float32 {
	t.Helper()
	rect, ok := tt.Find(text)
	if !ok || rect.H <= 0 {
		t.Fatalf("文本 %q 不可见: %q", text, tt.Texts())
	}
	return rect.Y
}

func accessByName(t *testing.T, tt *ui.Tester, role ui.Role, name string) ui.AccessInfo {
	t.Helper()
	info, ok := tt.AccessByRole(role, name)
	if !ok {
		t.Fatalf("控件 %q(%v) 不存在: %v", name, role, buttonsOf(tt))
	}
	return info
}

// intrinsicWidth 报告控件宽度明显小于可用宽度的比例上限，用于固有宽度断言。
func widthRatio(info ui.AccessInfo, width float32) float32 {
	return info.Bounds.W / width
}

// TestBillingPaginationFollowsTheDataArea 验收计划 Key change 4：分页固定在
// 数据区之后 —— 表格存在时在表格之后；空结果不渲染分页条。
func TestBillingPaginationFollowsTheDataArea(t *testing.T) {
	h := newB3SnapshotHarness(t, false, 1200, 780)
	h.a.navigate(RouteBilling)
	h.runAll()
	if !h.tt.HasText("用量记录") {
		t.Fatalf("账单未加载: %q", h.tt.Texts())
	}
	// 分页在 780px 视口之下属正常：用户读完记录向下滚动即可翻页。滚轮坐标
	// 取页面上半（查询卡区域），避免落在不滚动的嵌套表格上吞掉事件。
	h.tt.Scroll(850, 150, 0, 2000)
	h.tt.Frame()
	usage := findY(t, h.tt, "用量记录")
	next := findY(t, h.tt, "下一页")
	if next <= usage+40 {
		t.Fatalf("分页未移到数据区之后: 下一页 y=%v 标题 y=%v", next, usage)
	}
	// 表格虚拟化只渲染可视行，用渲染顺序断言记录行在分页之前：Texts
	// 按元素顺序输出，最后一条记录必须在“下一页”之前出现。
	texts := h.tt.Texts()
	lastRow, pageIdx := -1, -1
	for i, text := range texts {
		if strings.HasPrefix(text, "shot-") {
			lastRow = i
		}
		if text == "下一页" {
			pageIdx = i
		}
	}
	if lastRow < 0 || pageIdx < 0 || lastRow > pageIdx {
		t.Fatalf("记录行未排在分页之前: lastRow=%d pageIdx=%d", lastRow, pageIdx)
	}

	// 空结果不渲染分页条。
	empty := newHarness(t)
	empty.startAuthenticated()
	empty.a.navigate(RouteBilling)
	empty.runAll()
	if !empty.tt.HasText("没有匹配记录") {
		t.Fatalf("空态缺失: %q", empty.tt.Texts())
	}
	if empty.tt.HasText("下一页") || empty.tt.HasText("上一页") {
		t.Fatalf("空结果不应显示分页条: %q", empty.tt.Texts())
	}
}

// TestBillingStatsNotDuplicated 验收计划：删除 StatCard 下方的重复统计文案，
// 统计口径只出现一次。
func TestBillingStatsNotDuplicated(t *testing.T) {
	h := newB3SnapshotHarness(t, false, 1200, 780)
	h.a.navigate(RouteBilling)
	h.runAll()
	if h.tt.HasText("汇总仅供参考，以明细为准。") {
		t.Fatalf("重复统计文案未删除: %q", h.tt.Texts())
	}
}

// TestOverviewFootnotesMerged 验收计划：总览图表脚注已删除，扫描截止与原始
// RFC3339Nano 时间戳等实现细节不得以任何形式回到卡片上。
func TestOverviewFootnotesMerged(t *testing.T) {
	h := newB3SnapshotHarness(t, false, 1200, 780)
	if h.tt.HasText("扫描截止：") {
		t.Fatalf("总览仍逐行展示扫描截止细节: %q", h.tt.Texts())
	}
	if h.tt.HasText("若用量过多或分页变化，请重试") {
		t.Fatalf("总览仍逐行展示重试建议细节: %q", h.tt.Texts())
	}
	count := 0
	for _, text := range h.tt.Texts() {
		if strings.Contains(text, "T00:00:00") || strings.Contains(text, "T12:00:00") {
			count++
		}
	}
	if count > 0 {
		t.Fatalf("总览仍展示 %d 处原始 RFC3339 时间戳", count)
	}
}

// TestScrollPositionsTrackedOnOverviewAndBilling 验收计划：总览与账单滚动
// 位置经 TrackScroll 持久化，刷新后不会跳回顶部。
func TestScrollPositionsTrackedOnOverviewAndBilling(t *testing.T) {
	h := newB3SnapshotHarness(t, false, 960, 640)
	h.tt.Scroll(850, 480, 0, 420)
	h.tt.Frame()
	if h.a.overviewPage.view.Scroll.Y <= 0 {
		t.Fatalf("总览滚动未被跟踪: %+v", h.a.overviewPage.view.Scroll)
	}

	h.a.navigate(RouteBilling)
	h.runAll()
	// 滚轮坐标取查询卡区域：落在嵌套表格上会被表格自身的滚动吞掉，
	// 跟踪不到页面级 TrackScroll。
	h.tt.Scroll(850, 150, 0, 420)
	h.tt.Frame()
	if h.a.billingPage.view.Scroll.Y <= 0 {
		t.Fatalf("账单滚动未被跟踪: %+v", h.a.billingPage.view.Scroll)
	}
}

// TestShellBadgeKeepsIntrinsicWidth 验收计划 Key change 3：Badge 按内容宽
// 呈现，侧栏档位徽标不得在交叉轴被拉成整宽条。
func TestShellBadgeKeepsIntrinsicWidth(t *testing.T) {
	h := newHarness(t)
	h.startAuthenticated()
	h.tt.Frame()
	badge, ok := h.tt.Find("Pro")
	if !ok || badge.W <= 0 {
		t.Fatalf("档位徽标不可见: %q", h.tt.Texts())
	}
	if badge.W > 90 {
		t.Fatalf("徽标被拉伸为 %.1fpx 宽，超过内容宽上限", badge.W)
	}
}

// TestAgentCheckboxesShowGlobalMultiOptions 验收：每个 Agent 一行一个开关，
// 初始均未接入；点击开关直接走写入流水线登记/移除连接记录，行内选中态跟随
// 连接记录而不是本地勾选数组。
func TestAgentCheckboxesShowGlobalMultiOptions(t *testing.T) {
	h := uxBenchAgentHarness(t, 12, nil)
	h.tt.SetSize(1200, 780)
	h.tt.Frame()

	for _, retired := range []string{"用户沙箱", "项目沙箱", "选择项目目录", "沙箱安全边界", "选择演示作用域", "CodeBuddy"} {
		if h.tt.HasText(retired) {
			t.Fatalf("retired sandbox UI still visible: %q", retired)
		}
	}
	scrollAgentTriggerVisible(t, h, "WorkBuddy")
	for _, row := range []string{"Jushu 聚数", "WorkBuddy", "Codex"} {
		info, ok := h.tt.AccessByRole(ui.RoleSwitch, row)
		if !ok || info.Bounds.W <= 0 || info.Bounds.H <= 0 {
			t.Fatalf("agent switch %q invalid: %+v ok=%v", row, info, ok)
		}
		if info.Checked {
			t.Fatalf("initial agent switch %q must be unchecked (no connection records)", row)
		}
	}

	// 接入开关需要至少一个模型；真实点击开关中心而不是行标题文本。
	h.a.setAllAgentSyncModels(true)
	h.tt.Frame()
	scrollAgentTriggerVisible(t, h, "WorkBuddy")
	info, ok := h.tt.AccessByRole(ui.RoleSwitch, "WorkBuddy")
	if !ok {
		t.Fatal("WorkBuddy switch not visible")
	}
	h.tt.ClickAt(info.Bounds.X+info.Bounds.W/2, info.Bounds.Y+info.Bounds.H/2)
	h.runAll()
	h.tt.Frame()
	if _, ok := h.a.agentSyncPage.connections[ports.AgentWorkbuddy]; !ok {
		t.Fatalf("switch click did not register WorkBuddy connection: %s", b6SafePageSummary(&h.a.agentSyncPage))
	}
	wb, _ := h.tt.AccessByRole(ui.RoleSwitch, "WorkBuddy")
	js, _ := h.tt.AccessByRole(ui.RoleSwitch, "Jushu 聚数")
	if !wb.Checked || js.Checked {
		t.Fatalf("switch checked states out of sync: workbuddy=%v jushu=%v", wb.Checked, js.Checked)
	}

	// 再点同一开关断开：连接记录移除、开关回落。
	scrollAgentTriggerVisible(t, h, "WorkBuddy")
	info, ok = h.tt.AccessByRole(ui.RoleSwitch, "WorkBuddy")
	if !ok {
		t.Fatal("WorkBuddy switch lost after connect")
	}
	h.tt.ClickAt(info.Bounds.X+info.Bounds.W/2, info.Bounds.Y+info.Bounds.H/2)
	h.runAll()
	h.tt.Frame()
	if _, ok := h.a.agentSyncPage.connections[ports.AgentWorkbuddy]; ok {
		t.Fatal("second switch click did not remove WorkBuddy connection")
	}
	wb, _ = h.tt.AccessByRole(ui.RoleSwitch, "WorkBuddy")
	if wb.Checked {
		t.Fatal("WorkBuddy switch must fall back to unchecked after disconnect")
	}
}

func scrollAgentTriggerVisible(t *testing.T, h *harness, label string) {
	t.Helper()
	for i := 0; i < 12; i++ {
		rect, ok := h.tt.Find(label)
		if ok && rect.H > 0 && rect.Y >= 0 && rect.Y+rect.H <= 780 {
			return
		}
		h.tt.Scroll(850, 480, 0, 360)
		h.tt.Frame()
	}
	t.Fatalf("agent trigger %q never scrolled into view", label)
}

// TestAgentKeySelectShowsNameAndPrefix 验收文案口径：密钥选项显示
// “名称 · 前缀”，而不是裸 KeyID；KeyID 只承担绑定与消歧。
func TestAgentKeySelectShowsNameAndPrefix(t *testing.T) {
	h := uxBenchAgentHarness(t, 4, nil)
	h.tt.Frame()
	trigger, ok := selectTriggerOf(h.tt)
	if !ok {
		t.Fatalf("密钥下拉不存在: %v", buttonsOf(h.tt))
	}
	if !strings.Contains(trigger, " · ") || !strings.Contains(trigger, "fk-") {
		t.Fatalf("密钥选项未显示“名称 · 前缀”: %q", trigger)
	}
	if strings.HasPrefix(trigger, "key-") {
		t.Fatalf("密钥选项仍以裸 KeyID 开头: %q", trigger)
	}
}

// TestAgentCatalogUsesKeyedStableList 验收计划 Key change 5：模型目录用有
// 稳定身份、可视行渲染的列表承载 —— 大目录不再逐条堆叠在页面滚动里，
// 复选状态跟随模型身份而不是索引。
func TestAgentCatalogUsesKeyedStableList(t *testing.T) {
	h := uxBenchAgentHarness(t, 300, nil)
	h.tt.Frame()
	visible := 0
	for _, info := range h.tt.AccessAll() {
		if info.Role == ui.RoleCheckBox {
			visible++
		}
	}
	// 300 个模型必须经 ui.List 虚拟化：一帧渲染的行数远小于目录总量。
	if visible == 0 || visible > 80 {
		t.Fatalf("模型目录未按可视行渲染: 渲染 %d 行（目录 300）", visible)
	}
	_ = h.tt.Click("演示模型 0001 · chat-0001")
	h.tt.Frame()
	if len(h.a.agentSyncPage.view.ModelIDs) != 1 {
		t.Fatalf("模型勾选失败: %+v", h.a.agentSyncPage.view.ModelIDs)
	}
	// 全选再清空：身份列表的行状态不得错位到相邻模型。
	h.a.setAllAgentSyncModels(false)
	h.tt.Frame()
	_ = h.tt.Click("演示模型 0002 · chat-0002")
	h.tt.Frame()
	if len(h.a.agentSyncPage.view.ModelIDs) != 1 || h.a.agentSyncPage.view.ModelIDs[0] != "chat-0002" {
		t.Fatalf("行身份漂移: %+v", h.a.agentSyncPage.view.ModelIDs)
	}
}

// TestAPIKeyNamingAndTokensHeader 验收文案口径：页面与导航统一 “API Key”，
// 账单表头 Token 列统一用 “Token” 字样。
func TestAPIKeyNamingAndTokensHeader(t *testing.T) {
	h := newHarness(t)
	h.startAuthenticated()
	h.tt.Frame()
	if h.tt.HasText("APIKEY 管理") {
		t.Fatalf("导航仍使用 APIKEY 拼写: %q", h.tt.Texts())
	}
	if !h.tt.HasText("API Key 管理") {
		t.Fatalf("导航缺少 API Key 管理: %q", h.tt.Texts())
	}
	h2 := newB3SnapshotHarness(t, false, 1200, 780)
	h2.a.navigate(RouteBilling)
	h2.runAll()
	if !h2.tt.HasText("输入 Token") {
		t.Fatalf("账单表头缺少 Token 列名: %q", h2.tt.Texts())
	}
}

// TestRevokeDeleteUseDangerButtons 验收视觉分级：撤销/删除使用共享危险按钮
// 语义，而不再是与普通操作完全等价的默认按钮。
func TestRevokeDeleteUseDangerButtons(t *testing.T) {
	h := newHarness(t)
	startB4App(t, h, []apikey.Key{b4AppKey()})
	h.tt.Frame()
	for _, name := range []string{"撤销", "删除"} {
		info, ok := h.tt.AccessByRole(ui.RoleButton, name)
		if !ok {
			t.Fatalf("危险操作 %q 不存在: %v", name, buttonsOf(h.tt))
		}
		if info.RoleDescription != "危险按钮" {
			t.Fatalf("%q 缺少危险按钮语义: %+v", name, info)
		}
	}
}

// TestRetryLabelAfterDangerFailure 验收 apikeys/forms.go 前缀截断修复：
// 失败后重试文案不得出现“重试撤销”这类截断拼接；确认语义由说明文案承担。
func TestRetryLabelAfterDangerFailure(t *testing.T) {
	h := newHarness(t)
	startB4App(t, h, []apikey.Key{b4AppKey()})
	h.gw.RevokeKeyFunc = func(context.Context, string) error {
		return ports.NewBusinessError(5002, "网关拒绝撤销", "")
	}
	h.a.askRevokeAPIKey("key-1")
	h.tt.Frame()
	_ = h.tt.Click("确认撤销")
	h.runAll()
	h.tt.Frame()
	if h.tt.HasText("重试撤销") {
		t.Fatalf("重试按钮文案被前缀截断拼接: %q", h.tt.Texts())
	}
	if !h.tt.HasText("重试") {
		t.Fatalf("失败后缺少明确的重试按钮: %q", h.tt.Texts())
	}
}

// TestSubscriptionPaymentOpensCashierPanel 验收计划：付费方案 CTA 发起真实
// 支付并打开收银台面板（商品、金额、链接与复制/打开/关闭操作齐备），
// 支付结束后到账提示刷新订阅数据。
func TestSubscriptionPaymentOpensCashierPanel(t *testing.T) {
	h := newB5SnapshotHarness(t, false, 1440, 960)
	h.a.navigate(RouteSubscription)
	h.runAll()
	if !h.tt.HasText("升级到 Max") {
		t.Fatalf("订阅目录未加载: %q", h.tt.Texts())
	}
	if _, ok := h.tt.AccessByRole(ui.RoleButton, "升级到 Max"); !ok {
		t.Fatalf("付费方案 CTA 不存在: %v", buttonsOf(h.tt))
	}
	installPaymentStub(h)
	h.a.paymentPollDelay = time.Millisecond
	h.tt.Scroll(900, 500, 0, 620)
	h.tt.Frame()
	if err := h.tt.Click("升级到 Max"); err != nil {
		t.Fatal(err)
	}
	h.runAll()
	for _, text := range []string{"支付宝支付", "Max", "复制链接", "在浏览器打开", "关闭"} {
		if !h.tt.HasText(text) {
			t.Fatalf("收银台面板缺少 %q: %q", text, h.tt.Texts())
		}
	}
	if h.a.subscriptionPage.payment == nil || h.a.subscriptionPage.payment.Polling {
		t.Fatalf("同步驱动下支付应已到账停止轮询: %+v", h.a.subscriptionPage.payment)
	}
	if h.a.subscriptionPage.view.Toast.Msg != "支付成功，权益已到账。" {
		t.Fatalf("到账提示缺失: %q", h.a.subscriptionPage.view.Toast.Msg)
	}
}

// TestBillingTableHeightAdaptsToWindow 验收高度策略：表格高度随窗口增长，
// 不再固定为 330；最小窗口下仍保持可用高度。
func TestBillingTableHeightAdaptsToWindow(t *testing.T) {
	h := newB3SnapshotHarness(t, false, 1200, 780)
	h.a.navigate(RouteBilling)
	h.runAll()
	table, ok := h.tt.AccessByRole(ui.RoleTable, "消耗账单用量记录")
	if !ok {
		t.Fatalf("用量表格不存在: %q", h.tt.Texts())
	}
	h.tt.SetSize(1440, 960)
	h.tt.Frame()
	taller, ok := h.tt.AccessByRole(ui.RoleTable, "消耗账单用量记录")
	if !ok {
		t.Fatal("调大窗口后表格消失")
	}
	if taller.Bounds.H <= table.Bounds.H {
		t.Fatalf("表格高度未随窗口增长: 780→%.1f 960→%.1f", table.Bounds.H, taller.Bounds.H)
	}
	h.tt.SetSize(960, 640)
	h.tt.Frame()
	small, ok := h.tt.AccessByRole(ui.RoleTable, "消耗账单用量记录")
	if !ok || small.Bounds.H < 120 { // Linux Noto CJK 下为 134，仍可展示多行

		t.Fatalf("最小窗口表格高度不可用: %+v", small.Bounds)
	}
}

// accessSegmentedByName 找到包含名为 name 的分段的分段控件边界：分段控件
// 本身暴露 RoleRadioGroup（MyGo 分段实现），其段是 RoleRadio。
func accessSegmentedByName(tt *ui.Tester, name string) (ui.AccessInfo, bool) {
	segment, ok := tt.AccessByRole(ui.RoleRadio, name)
	if !ok {
		return ui.AccessInfo{}, false
	}
	for _, info := range tt.AccessAll() {
		if info.Role != ui.RoleRadioGroup {
			continue
		}
		if info.Bounds.X <= segment.Bounds.X && info.Bounds.Y <= segment.Bounds.Y &&
			info.Bounds.X+info.Bounds.W >= segment.Bounds.X+segment.Bounds.W &&
			info.Bounds.Y+info.Bounds.H >= segment.Bounds.Y+segment.Bounds.H {
			return info, true
		}
	}
	return segment, true
}

func segmentedNames(tt *ui.Tester) []string {
	var out []string
	for _, info := range tt.AccessAll() {
		if info.Role == ui.RoleRadio {
			out = append(out, info.Name)
		}
	}
	return out
}

// selectTriggerOf 返回第一个非日期弹出按钮（密钥下拉）的显示文本。
func selectTriggerOf(tt *ui.Tester) (string, bool) {
	for _, info := range tt.AccessAll() {
		if info.Role == ui.RolePopUpButton && !strings.Contains(info.Value, "/") && info.Value != "" {
			return info.Value, true
		}
	}
	return "", false
}

// findNearestTextBelow 返回 y 之后第一处包含 fragment 的文本位置。
func findNearestTextBelow(tt *ui.Tester, fragment string, y float32) (ui.Rect, bool) {
	var best ui.Rect
	found := false
	for _, text := range tt.Texts() {
		if !strings.Contains(text, fragment) {
			continue
		}
		rect, ok := tt.Find(text)
		if !ok || rect.Y < y {
			continue
		}
		if !found || rect.Y < best.Y {
			best, found = rect, true
		}
	}
	return best, found
}
