// Package portstest 提供 ports 端口的标准库测试替身（类比 net/http/httptest）：
// 后续批次 app/views 层的测试只能依赖本包，不得 import internal/adapter。
//
// 替身统一采用「函数字段」风格：nil 字段返回零值与 nil 错误（或可配置的
// 默认值），需要定制行为的用例直接给字段赋函数。
package portstest

import (
	"context"

	"flow-router/internal/domain/apikey"
	"flow-router/internal/domain/billing"
	"flow-router/internal/domain/catalog"
	"flow-router/internal/domain/member"
	"flow-router/internal/ports"
)

// NewTokens 返回一对非空测试令牌。
func NewTokens() ports.Tokens {
	return ports.Tokens{Token: "test-access-token", RefreshToken: "test-refresh-token"}
}

// GatewayStub ports.Gateway 的函数字段桩（实现 ports.Gateway）。
type GatewayStub struct {
	LoginFunc            func(ctx context.Context, in member.LoginInput) (ports.Tokens, error)
	RegisterFunc         func(ctx context.Context, in member.RegisterInput) error
	SendRegisterCodeFunc func(ctx context.Context, email string) error
	RefreshFunc          func(ctx context.Context, refreshToken string) (ports.Tokens, error)
	LogoutFunc           func(ctx context.Context, refreshToken string) error
	MeFunc               func(ctx context.Context) (member.Profile, error)
	ChangePasswordFunc   func(ctx context.Context, in member.ChangePasswordInput) error

	BalanceFunc            func(ctx context.Context) (billing.Balance, error)
	CreditsFunc            func(ctx context.Context) (billing.CreditSummary, error)
	UsageFunc              func(ctx context.Context, q billing.UsageQuery) (billing.Page[billing.UsageRecord], error)
	PlansFunc              func(ctx context.Context) ([]billing.Plan, error)
	PacksFunc              func(ctx context.Context) ([]billing.Pack, error)
	CreateOrderFunc        func(ctx context.Context, in billing.CreateOrderInput) (billing.Order, error)
	CreateOrderPaymentFunc func(ctx context.Context, orderID string) (billing.PaymentCheckout, error)
	OrderFunc              func(ctx context.Context, orderID string) (billing.Order, error)

	ListKeysFunc  func(ctx context.Context) ([]apikey.Key, error)
	CreateKeyFunc func(ctx context.Context, in apikey.CreateInput) (apikey.Key, string, error)
	UpdateKeyFunc func(ctx context.Context, keyID string, in apikey.UpdateInput) error
	RevokeKeyFunc func(ctx context.Context, keyID string) error
	DeleteKeyFunc func(ctx context.Context, keyID string) error
	ModelsFunc    func(ctx context.Context) ([]catalog.Model, error)
}

func (s *GatewayStub) Login(ctx context.Context, in member.LoginInput) (ports.Tokens, error) {
	if s.LoginFunc == nil {
		return ports.Tokens{}, nil
	}
	return s.LoginFunc(ctx, in)
}

func (s *GatewayStub) Register(ctx context.Context, in member.RegisterInput) error {
	if s.RegisterFunc == nil {
		return nil
	}
	return s.RegisterFunc(ctx, in)
}

func (s *GatewayStub) SendRegisterCode(ctx context.Context, email string) error {
	if s.SendRegisterCodeFunc == nil {
		return nil
	}
	return s.SendRegisterCodeFunc(ctx, email)
}

func (s *GatewayStub) Refresh(ctx context.Context, refreshToken string) (ports.Tokens, error) {
	if s.RefreshFunc == nil {
		return ports.Tokens{}, nil
	}
	return s.RefreshFunc(ctx, refreshToken)
}

func (s *GatewayStub) Logout(ctx context.Context, refreshToken string) error {
	if s.LogoutFunc == nil {
		return nil
	}
	return s.LogoutFunc(ctx, refreshToken)
}

func (s *GatewayStub) Me(ctx context.Context) (member.Profile, error) {
	if s.MeFunc == nil {
		return member.Profile{}, nil
	}
	return s.MeFunc(ctx)
}

func (s *GatewayStub) ChangePassword(ctx context.Context, in member.ChangePasswordInput) error {
	if s.ChangePasswordFunc == nil {
		return nil
	}
	return s.ChangePasswordFunc(ctx, in)
}

func (s *GatewayStub) Balance(ctx context.Context) (billing.Balance, error) {
	if s.BalanceFunc == nil {
		return billing.Balance{}, nil
	}
	return s.BalanceFunc(ctx)
}

func (s *GatewayStub) Credits(ctx context.Context) (billing.CreditSummary, error) {
	if s.CreditsFunc == nil {
		return billing.CreditSummary{}, nil
	}
	return s.CreditsFunc(ctx)
}

func (s *GatewayStub) Usage(ctx context.Context, q billing.UsageQuery) (billing.Page[billing.UsageRecord], error) {
	if s.UsageFunc == nil {
		return billing.Page[billing.UsageRecord]{}, nil
	}
	return s.UsageFunc(ctx, q)
}

func (s *GatewayStub) Plans(ctx context.Context) ([]billing.Plan, error) {
	if s.PlansFunc == nil {
		return nil, nil
	}
	return s.PlansFunc(ctx)
}

func (s *GatewayStub) Packs(ctx context.Context) ([]billing.Pack, error) {
	if s.PacksFunc == nil {
		return nil, nil
	}
	return s.PacksFunc(ctx)
}

func (s *GatewayStub) CreateOrder(ctx context.Context, in billing.CreateOrderInput) (billing.Order, error) {
	if s.CreateOrderFunc == nil {
		return billing.Order{}, nil
	}
	return s.CreateOrderFunc(ctx, in)
}

func (s *GatewayStub) CreateOrderPayment(ctx context.Context, orderID string) (billing.PaymentCheckout, error) {
	if s.CreateOrderPaymentFunc == nil {
		return billing.PaymentCheckout{}, nil
	}
	return s.CreateOrderPaymentFunc(ctx, orderID)
}

func (s *GatewayStub) Order(ctx context.Context, orderID string) (billing.Order, error) {
	if s.OrderFunc == nil {
		return billing.Order{}, nil
	}
	return s.OrderFunc(ctx, orderID)
}

func (s *GatewayStub) List(ctx context.Context) ([]apikey.Key, error) {
	if s.ListKeysFunc == nil {
		return nil, nil
	}
	return s.ListKeysFunc(ctx)
}

func (s *GatewayStub) Create(ctx context.Context, in apikey.CreateInput) (apikey.Key, string, error) {
	if s.CreateKeyFunc == nil {
		return apikey.Key{}, "", nil
	}
	return s.CreateKeyFunc(ctx, in)
}

func (s *GatewayStub) Update(ctx context.Context, keyID string, in apikey.UpdateInput) error {
	if s.UpdateKeyFunc == nil {
		return nil
	}
	return s.UpdateKeyFunc(ctx, keyID, in)
}

func (s *GatewayStub) Revoke(ctx context.Context, keyID string) error {
	if s.RevokeKeyFunc == nil {
		return nil
	}
	return s.RevokeKeyFunc(ctx, keyID)
}

func (s *GatewayStub) Delete(ctx context.Context, keyID string) error {
	if s.DeleteKeyFunc == nil {
		return nil
	}
	return s.DeleteKeyFunc(ctx, keyID)
}

func (s *GatewayStub) Models(ctx context.Context) ([]catalog.Model, error) {
	if s.ModelsFunc == nil {
		return nil, nil
	}
	return s.ModelsFunc(ctx)
}

// 编译期契约：桩必须满足端口。
var (
	_ ports.Gateway = (*GatewayStub)(nil)
)
