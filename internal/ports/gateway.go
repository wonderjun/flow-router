package ports

import (
	"context"

	"flow-router/internal/domain/apikey"
	"flow-router/internal/domain/billing"
	"flow-router/internal/domain/catalog"
	"flow-router/internal/domain/member"
)

// Tokens 登录/刷新颁发的令牌对。
type Tokens struct {
	// Token 短期访问令牌（经 WithAccessToken 注入后续请求）。
	Token string
	// RefreshToken 长期刷新令牌（轮换使用，仅 refresh/logout 消费）。
	RefreshToken string
}

// Auth 认证与账户端口。
//
// 端口方法不接收 token：鉴权信息经 ctx 传递（WithAccessToken），
// 注入与刷新由 app/adapter 层负责。
type Auth interface {
	// Login 登录（POST /api/v1/auth/login）。
	Login(ctx context.Context, in member.LoginInput) (Tokens, error)
	// Register 注册（POST /api/v1/auth/register），成功不自动登录。
	Register(ctx context.Context, in member.RegisterInput) error
	// SendRegisterCode 发送注册邮箱验证码（POST /api/v1/auth/register/send-code）。
	SendRegisterCode(ctx context.Context, email string) error
	// Refresh 刷新令牌（POST /api/v1/auth/refresh），轮换返回新令牌对。
	Refresh(ctx context.Context, refreshToken string) (Tokens, error)
	// Logout 登出并吊销刷新令牌（POST /api/v1/auth/logout）。
	Logout(ctx context.Context, refreshToken string) error
	// Me 当前用户信息，含当前订阅（GET /api/v1/auth/me）。
	Me(ctx context.Context) (member.Profile, error)
	// ChangePassword 修改密码（POST /api/v1/user/change-password）。
	ChangePassword(ctx context.Context, in member.ChangePasswordInput) error
}

// Billing 计费端口（GET /api/v1/billing/{balance,credits,usage,plans,packs} 与
// /api/v1/billing/order*）。
type Billing interface {
	// Balance 余额、当前订阅与权益矩阵。
	Balance(ctx context.Context) (billing.Balance, error)
	// Credits 积分轻量汇总（周期总额/已用 + 累计发放）。
	Credits(ctx context.Context) (billing.CreditSummary, error)
	// Usage 用量分页记录（半开时间区间）。网关单页上限 100，Page 回显
	// 生效的 CurrentPage/PageSize；需要全量的调用方必须自行翻页。
	Usage(ctx context.Context, q billing.UsageQuery) (billing.Page[billing.UsageRecord], error)
	// Plans 启用的会员档位列表（公开，无需登录；不含 free 档）。
	Plans(ctx context.Context) ([]billing.Plan, error)
	// Packs 启用的积分包列表（公开，无需登录；kind=recharge 为余额充值条目）。
	Packs(ctx context.Context) ([]billing.Pack, error)
	// CreateOrder 创建支付订单（POST /api/v1/billing/order），初始为待支付。
	// 写操作不重试：适配器失败后由用户重新发起。
	CreateOrder(ctx context.Context, in billing.CreateOrderInput) (billing.Order, error)
	// CreateOrderPayment 发起支付（POST /api/v1/billing/order/{orderId}/pay），
	// 返回收银台链接、二维码图片地址与支付过期时刻。订单不可支付等业务失败
	// 以业务错误返回（如 3036）。
	CreateOrderPayment(ctx context.Context, orderID string) (billing.PaymentCheckout, error)
	// Order 查询订单（GET /api/v1/billing/order/{orderId}），供支付轮询。
	Order(ctx context.Context, orderID string) (billing.Order, error)
}

// APIKeys API 密钥端口（/api/v1/apikey/*）。
type APIKeys interface {
	// List 当前会员的密钥列表。端口一次返回全量：网关该端点 pageSize
	// 无上限，HTTP 实现须一次拉全（不走分页透传）。
	List(ctx context.Context) ([]apikey.Key, error)
	// Create 创建密钥；明文仅本次返回（返回值第二项），之后只有前缀。
	Create(ctx context.Context, in apikey.CreateInput) (apikey.Key, string, error)
	// Update 更新密钥（指针三态语义见 apikey.UpdateInput）；成功后由调用方刷新列表。
	Update(ctx context.Context, keyID string, in apikey.UpdateInput) error
	// Revoke 吊销密钥（状态置 revoked，不删除）。
	Revoke(ctx context.Context, keyID string) error
	// Delete 删除密钥。
	Delete(ctx context.Context, keyID string) error
}

// Catalog 会员模型目录端口（GET /v1/models，JWT 鉴权，需登录）。
type Catalog interface {
	Models(ctx context.Context) ([]catalog.Model, error)
}

// Gateway 聚合网关端口：用户控制台对 LLM 中转网关的全部远端能力。
// 生产实现为 HTTP 适配器（后续批次），演示实现为 internal/adapter/fake。
type Gateway interface {
	Auth
	Billing
	APIKeys
	Catalog
}
