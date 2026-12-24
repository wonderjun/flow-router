package gatewayhttp

import (
	"context"
	"strings"

	"flow-router/internal/domain/member"
	"flow-router/internal/ports"
)

type loginRequest struct {
	UserName string `json:"userName"`
	Password string `json:"password"`
}

type registerRequest struct {
	UserName string `json:"userName"`
	Email    string `json:"email"`
	Password string `json:"password"`
	Code     string `json:"code"`
}

type emailRequest struct {
	Email string `json:"email"`
}

type refreshRequest struct {
	RefreshToken string `json:"refreshToken"`
}

type changePasswordRequest struct {
	OldPassword string `json:"oldPassword"`
	NewPassword string `json:"newPassword"`
}

type tokenResponse struct {
	Token        string `json:"token"`
	RefreshToken string `json:"refreshToken"`
}

func (g *Gateway) Login(ctx context.Context, in member.LoginInput) (ports.Tokens, error) {
	var data tokenResponse
	err := g.do(ctx, requestSpec{
		method: "POST",
		path:   "/api/v1/auth/login",
		body:   loginRequest{UserName: in.Identifier, Password: in.Password},
	}, &data, true)
	if err != nil {
		return ports.Tokens{}, err
	}
	if strings.TrimSpace(data.Token) == "" || strings.TrimSpace(data.RefreshToken) == "" {
		return ports.Tokens{}, unavailable("gateway returned an incomplete token pair")
	}
	return ports.Tokens{Token: data.Token, RefreshToken: data.RefreshToken}, nil
}

func (g *Gateway) Register(ctx context.Context, in member.RegisterInput) error {
	return g.do(ctx, requestSpec{
		method: "POST",
		path:   "/api/v1/auth/register",
		body: registerRequest{
			UserName: in.UserName,
			Email:    in.Email,
			Password: in.Password,
			Code:     in.Code,
		},
	}, nil, false)
}

func (g *Gateway) SendRegisterCode(ctx context.Context, email string) error {
	return g.do(ctx, requestSpec{
		method: "POST",
		path:   "/api/v1/auth/register/send-code",
		body:   emailRequest{Email: email},
	}, nil, false)
}

func (g *Gateway) Refresh(ctx context.Context, refreshToken string) (ports.Tokens, error) {
	var data tokenResponse
	err := g.do(ctx, requestSpec{
		method: "POST",
		path:   "/api/v1/auth/refresh",
		body:   refreshRequest{RefreshToken: refreshToken},
	}, &data, true)
	if err != nil {
		return ports.Tokens{}, err
	}
	if strings.TrimSpace(data.Token) == "" || strings.TrimSpace(data.RefreshToken) == "" {
		return ports.Tokens{}, unavailable("gateway returned an incomplete token pair")
	}
	return ports.Tokens{Token: data.Token, RefreshToken: data.RefreshToken}, nil
}

func (g *Gateway) Logout(ctx context.Context, refreshToken string) error {
	return g.do(ctx, requestSpec{
		method: "POST",
		path:   "/api/v1/auth/logout",
		body:   refreshRequest{RefreshToken: refreshToken},
	}, nil, false)
}

func (g *Gateway) Me(ctx context.Context) (member.Profile, error) {
	var profile member.Profile
	if err := g.do(ctx, requestSpec{
		method:        "GET",
		path:          "/api/v1/auth/me",
		authenticated: true,
	}, &profile, true); err != nil {
		return member.Profile{}, err
	}
	if strings.TrimSpace(profile.UserID) == "" || strings.TrimSpace(profile.UserName) == "" || profile.RegisterTime.IsZero() {
		return member.Profile{}, unavailable("gateway returned an incomplete member profile")
	}
	return profile, nil
}

func (g *Gateway) ChangePassword(ctx context.Context, in member.ChangePasswordInput) error {
	return g.do(ctx, requestSpec{
		method:        "POST",
		path:          "/api/v1/user/change-password",
		body:          changePasswordRequest{OldPassword: in.OldPassword, NewPassword: in.NewPassword},
		authenticated: true,
	}, nil, false)
}
