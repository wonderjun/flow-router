package kit

import (
	_ "embed"

	"github.com/egoist/mygo/ui"
)

// 本包图标取自 Lucide 图标库（ISC 许可证）：https://lucide.dev 。
// Lucide ISC License: https://lucide.dev/license （Copyright (c) for
// portions of Lucide are held by Lucide Contributors; based on Feather,
// Copyright (c) 2013-7 Cole Bemis）。仅按原样内嵌路径数据，未做修改。

var (
	//go:embed icons/layout-dashboard.svg
	layoutDashboardSVG []byte
	//go:embed icons/receipt.svg
	receiptSVG []byte
	//go:embed icons/key-round.svg
	keyRoundSVG []byte
	//go:embed icons/arrow-left-right.svg
	arrowLeftRightSVG []byte
	//go:embed icons/user-round.svg
	userRoundSVG []byte
	//go:embed icons/credit-card.svg
	creditCardSVG []byte
	//go:embed icons/log-out.svg
	logOutSVG []byte
	//go:embed icons/copy.svg
	copySVG []byte
	//go:embed icons/check.svg
	checkSVG []byte
	//go:embed icons/triangle-alert.svg
	triangleAlertSVG []byte
	//go:embed icons/info.svg
	infoSVG []byte
	//go:embed icons/crown.svg
	crownSVG []byte
	//go:embed icons/calendar.svg
	calendarSVG []byte
	//go:embed icons/boxes.svg
	boxesSVG []byte
)

// 图标在包初始化时解析一次（MustParseSVG：内嵌资源损坏属于程序错误）。
var (
	// Dashboard 总览页图标。
	Dashboard = ui.MustParseSVG(layoutDashboardSVG)
	// Receipt 消耗账单页图标。
	Receipt = ui.MustParseSVG(receiptSVG)
	// KeyRound API Key 管理页图标。
	KeyRound = ui.MustParseSVG(keyRoundSVG)
	// ArrowsLeftRight Agent 同步页图标。
	ArrowsLeftRight = ui.MustParseSVG(arrowLeftRightSVG)
	// User 个人信息图标。
	User = ui.MustParseSVG(userRoundSVG)
	// CreditCard 订阅管理图标。
	CreditCard = ui.MustParseSVG(creditCardSVG)
	// LogOut 退出登录图标。
	LogOut = ui.MustParseSVG(logOutSVG)
	// Copy 复制图标。
	Copy = ui.MustParseSVG(copySVG)
	// Check 完成图标。
	Check = ui.MustParseSVG(checkSVG)
	// TriangleAlert 警示图标。
	TriangleAlert = ui.MustParseSVG(triangleAlertSVG)
	// Info 信息图标。
	Info = ui.MustParseSVG(infoSVG)
	// Crown 会员档位图标。
	Crown = ui.MustParseSVG(crownSVG)
	// Calendar 日期范围图标。
	Calendar = ui.MustParseSVG(calendarSVG)
	// Boxes 模型页图标。
	Boxes = ui.MustParseSVG(boxesSVG)
)
