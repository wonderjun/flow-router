// Package fake 是 ports.Gateway 的内存演示实现：确定性种子数据 +
// 固定随机源 + sync.Mutex 保护，供首批 UI 开发联调与 adaptertest 契约验证。
// 真实 HTTP 适配器为后续批次；两个演示账号见 seed.go。
//
// 与网关的已知简化差异：登录凭据明文比对（不建模哈希）、刷新令牌不建模
// 过期时间（TTL）、验证码不落库（任意 6 位数字均接受）。
package fake

import (
	"context"
	"math/rand/v2"
	"sync"
	"time"

	"flow-router/internal/domain/apikey"
	"flow-router/internal/domain/billing"
	"flow-router/internal/domain/catalog"
	"flow-router/internal/ports"
)

// Options 构造参数；零值即可用（now = time.Now）。
type Options struct {
	// Now 时钟注入（测试用）；nil 取 time.Now。
	Now func() time.Time
}

// 业务码（对齐 gateway 公开语义的最小集合；5003/5004 为未登录类）。
const (
	codeUnauthorized       = 5003 // 未登录
	codeTokenInvalid       = 5004 // 令牌无效（含刷新令牌）
	codeParamInvalid       = 1001 // 参数校验失败
	codeCredentialMismatch = 1002 // 用户名或密码错误
	codeSendCooldown       = 1003 // 验证码发送冷却中
	codeNotFound           = 1004 // 资源不存在
	codeOrderNotPayable    = 3036 // 订单不可支付
	codeRechargeAmount     = 3037 // 充值金额非法，最低 10 元
)

// Gateway 内存演示网关，实现 ports.Gateway。
type Gateway struct {
	mu  sync.Mutex
	now func() time.Time
	rng *rand.Rand

	accounts   map[string]*account // userName → 账号
	access     map[string]string   // accessToken → userName
	refresh    map[string]*refreshRow
	sendCodeAt map[string]time.Time // 归一化邮箱 → 上次发送验证码时刻
	orders     map[string]*orderRow

	plans  []billing.Plan
	packs  []billing.Pack
	models []catalog.Model

	seq int // 请求/密钥等序号源（保证 ID 确定性）
}

// refreshRow 刷新令牌行：吊销原因区分登出重放（幂等拒绝）与轮换后复用
// （判泄露，收缴全部会话）。演示实现不建模刷新令牌的过期时间（TTL）。
type refreshRow struct {
	user    string
	revoked bool
	reason  string // "" 未吊销；logout / rotate
}

// account 演示账号的内存聚合（凭据 + 订阅 + 积分 + 密钥 + 用量）。
type account struct {
	userID       string
	userName     string
	email        string
	password     string
	registerTime time.Time

	subscription    *subRow // nil 表示无订阅
	grants          []billing.Grant
	cycleCredits    float64 // 当前周期发放总额（credits 汇总口径）
	lifetimeGranted float64 // 全状态累计发放

	keys   []apikey.Key
	usage  []billing.UsageRecord
	seqKey int // 账号内密钥自增序号
}

// subRow 当前订阅行。
type subRow struct {
	subID    string
	planID   string
	planCode string
	planName string
	startAt  time.Time
	expireAt time.Time
}

// New 构造演示网关并注入种子数据。
func New(opts ...Options) *Gateway {
	var o Options
	if len(opts) > 0 {
		o = opts[0]
	}
	nowFn := o.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	g := &Gateway{
		now:        nowFn,
		rng:        rand.New(rand.NewPCG(0x666c, 0x7772)), // 固定种子：演示数据确定性
		accounts:   map[string]*account{},
		access:     map[string]string{},
		refresh:    map[string]*refreshRow{},
		sendCodeAt: map[string]time.Time{},
		orders:     map[string]*orderRow{},
	}
	g.seed(g.now())
	return g
}

// 编译期契约：演示实现必须满足聚合网关端口。
var _ ports.Gateway = (*Gateway)(nil)

// currentTime 取当前时刻（秒精度，与种子口径一致）。
func (g *Gateway) currentTime() time.Time {
	return g.now().Truncate(time.Second)
}

// userLocked 从 ctx 解析访问令牌并定位账号；未登录/令牌未知返回未登录类
// 错误（ports.IsUnauthenticated 为 true）。须持锁调用。
func (g *Gateway) userLocked(ctx context.Context) (*account, error) {
	token := ports.AccessTokenFrom(ctx)
	if token == "" {
		return nil, ports.NewUnauthenticatedError(codeUnauthorized, "未登录", "")
	}
	user, ok := g.access[token]
	if !ok {
		return nil, ports.NewUnauthenticatedError(codeTokenInvalid, "访问令牌无效", "")
	}
	acc, ok := g.accounts[user]
	if !ok {
		return nil, ports.NewUnauthenticatedError(codeTokenInvalid, "访问令牌无效", "")
	}
	return acc, nil
}

// errBusiness 构造业务错误。
func errBusiness(code int, message string) *ports.Error {
	return ports.NewBusinessError(code, message, "")
}

// nextID 生成确定性序号 ID（prefix + 自增序号）。
func (g *Gateway) nextID(prefix string) string {
	g.seq++
	return prefix + "-" + strconvSeq(g.seq)
}

// strconvSeq 序号定宽化（保持字典序稳定）。
func strconvSeq(n int) string {
	const digits = "00000"
	s := ""
	for n > 0 {
		s = string(rune('0'+n%10)) + s
		n /= 10
	}
	if len(s) < len(digits) {
		s = digits[:len(digits)-len(s)] + s
	}
	return s
}
