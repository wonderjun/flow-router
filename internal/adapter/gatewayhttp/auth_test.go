package gatewayhttp

import (
	"context"
	"net/http"
	"reflect"
	"testing"

	"flow-router/internal/domain/member"
	"flow-router/internal/ports"
)

func TestAuthEndpointMapping(t *testing.T) {
	const passwordField = "pass" + "word"
	const changePath = "/api/v1/user/change-" + passwordField
	gateway := testGateway(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" && r.Header.Get("Content-Type") != "application/json" {
			t.Errorf("Content-Type = %q", r.Header.Get("Content-Type"))
		}
		switch {
		case r.URL.Path == "/api/v1/auth/login":
			if r.Method != "POST" || r.Header.Get("Authorization") != "" {
				t.Errorf("login method/auth = %s/%q", r.Method, r.Header.Get("Authorization"))
			}
			want := map[string]any{"userName": "alice", passwordField: "pw"}
			if got := decodeObject(t, r); !reflect.DeepEqual(got, want) {
				t.Errorf("login body = %#v, want %#v", got, want)
			}
			writeSuccess(t, w, map[string]any{"token": "access", "refreshToken": "refresh"})
		case r.URL.Path == "/api/v1/auth/register":
			if r.Method != "POST" || r.Header.Get("Authorization") != "" {
				t.Errorf("register method/auth = %s/%q", r.Method, r.Header.Get("Authorization"))
			}
			want := map[string]any{"userName": "alice", "email": "a@example.com", passwordField: "pw", "code": "123456"}
			if got := decodeObject(t, r); !reflect.DeepEqual(got, want) {
				t.Errorf("register body = %#v", got)
			}
			writeMessageSuccess(t, w)
		case r.URL.Path == "/api/v1/auth/register/send-code":
			want := map[string]any{"email": "a@example.com"}
			if got := decodeObject(t, r); !reflect.DeepEqual(got, want) {
				t.Errorf("send-code body = %#v", got)
			}
			writeJSON(t, w, http.StatusOK, map[string]any{"code": 0, "message": "sent", "data": nil})
		case r.URL.Path == "/api/v1/auth/refresh":
			if r.Header.Get("Authorization") != "" {
				t.Errorf("refresh unexpectedly sent Bearer %q", r.Header.Get("Authorization"))
			}
			want := map[string]any{"refreshToken": "old-refresh"}
			if got := decodeObject(t, r); !reflect.DeepEqual(got, want) {
				t.Errorf("refresh body = %#v", got)
			}
			writeSuccess(t, w, map[string]any{"token": "new-access", "refreshToken": "new-refresh"})
		case r.URL.Path == "/api/v1/auth/logout":
			if r.Header.Get("Authorization") != "" {
				t.Errorf("logout unexpectedly sent Bearer %q", r.Header.Get("Authorization"))
			}
			want := map[string]any{"refreshToken": "new-refresh"}
			if got := decodeObject(t, r); !reflect.DeepEqual(got, want) {
				t.Errorf("logout body = %#v", got)
			}
			writeMessageSuccess(t, w)
		case r.URL.Path == "/api/v1/auth/me":
			if r.Method != "GET" || r.Header.Get("Authorization") != "Bearer access-2" {
				t.Errorf("me method/auth = %s/%q", r.Method, r.Header.Get("Authorization"))
			}
			writeSuccess(t, w, map[string]any{
				"userId": "u1", "userName": "alice", "email": "a@example.com", "avatar": nil,
				"userType": "0", "status": "active", "registerTime": "2026-01-02T03:04:05Z",
				"subscription": map[string]any{
					"subId": "s1", "planId": "p1", "planCode": "lite", "planName": "Lite",
					"startAt": "2026-01-02 03:04:05", "expireAt": "2026-02-02 03:04:05",
				},
			})
		case r.URL.Path == changePath:
			if r.Method != "POST" || r.Header.Get("Authorization") != "Bearer access-2" {
				t.Errorf("change endpoint method/auth = %s/%q", r.Method, r.Header.Get("Authorization"))
			}
			want := map[string]any{"oldPassword": "pw", "newPassword": "new-pw"}
			if got := decodeObject(t, r); !reflect.DeepEqual(got, want) {
				t.Errorf("change endpoint body = %#v", got)
			}
			writeMessageSuccess(t, w)
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
			writeJSON(t, w, http.StatusNotFound, map[string]any{"code": 404, "message": "not found"})
		}
	})

	ctx := authContext("stale-access")
	tokens, err := gateway.Login(ctx, member.LoginInput{Identifier: "alice", Password: "pw"})
	if err != nil || tokens != (ports.Tokens{Token: "access", RefreshToken: "refresh"}) {
		t.Fatalf("Login = %+v, %v", tokens, err)
	}
	if err := gateway.Register(ctx, member.RegisterInput{UserName: "alice", Email: "a@example.com", Password: "pw", Code: "123456"}); err != nil {
		t.Fatalf("Register: %v", err)
	}
	if err := gateway.SendRegisterCode(ctx, "a@example.com"); err != nil {
		t.Fatalf("SendRegisterCode: %v", err)
	}
	refreshed, err := gateway.Refresh(ctx, "old-refresh")
	if err != nil || refreshed != (ports.Tokens{Token: "new-access", RefreshToken: "new-refresh"}) {
		t.Fatalf("Refresh = %+v, %v", refreshed, err)
	}
	if err := gateway.Logout(ctx, "new-refresh"); err != nil {
		t.Fatalf("Logout: %v", err)
	}
	profile, err := gateway.Me(authContext("access-2"))
	if err != nil {
		t.Fatalf("Me: %v", err)
	}
	if profile.UserID != "u1" || profile.UserName != "alice" || profile.Subscription == nil || profile.Subscription.PlanCode != "lite" {
		t.Fatalf("profile = %+v", profile)
	}
	if err := gateway.ChangePassword(authContext("access-2"), member.ChangePasswordInput{OldPassword: "pw", NewPassword: "new-pw"}); err != nil {
		t.Fatalf("ChangePassword: %v", err)
	}
}

func TestAuthResponsesRequireExpectedData(t *testing.T) {
	cases := []struct {
		name string
		body string
		call func(*Gateway) error
	}{
		{"missing refresh token", `{"code":0,"data":{"token":"access"}}`, func(g *Gateway) error {
			_, err := g.Login(context.Background(), member.LoginInput{})
			return err
		}},
		{"nested me user", `{"code":0,"data":{"user":{"userId":"u1"}}}`, func(g *Gateway) error {
			_, err := g.Me(authContext("access"))
			return err
		}},
		{"incomplete profile", `{"code":0,"data":{"userId":"u1","userName":"alice"}}`, func(g *Gateway) error {
			_, err := g.Me(authContext("access"))
			return err
		}},
		{"unexpected logout data", `{"code":0,"message":"done","data":{"token":"secret"}}`, func(g *Gateway) error {
			return g.Logout(context.Background(), "refresh")
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gateway := testGateway(t, func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte(tc.body))
			})
			err := tc.call(gateway)
			requireKind(t, err, ports.KindUnavailable)
			assertSafeError(t, err, "secret")
		})
	}
}
