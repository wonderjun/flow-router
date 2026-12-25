package gatewayhttp

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"flow-router/internal/domain/apikey"
	"flow-router/internal/domain/member"
	"flow-router/internal/ports"
)

func TestNewValidatesRootOriginAndDefaults(t *testing.T) {
	gateway, err := New(DefaultOrigin)
	if err != nil {
		t.Fatalf("New(DefaultOrigin): %v", err)
	}
	if gateway.origin.String() != DefaultOrigin {
		t.Fatalf("origin = %q, want %q", gateway.origin, DefaultOrigin)
	}
	client, ok := gateway.client.(*http.Client)
	if !ok || client.Timeout != defaultTimeout || client.CheckRedirect == nil {
		t.Fatalf("default client is not bounded: %#v", gateway.client)
	}
	if _, err := New("https://example.com/"); err != nil {
		t.Fatalf("root slash should be accepted: %v", err)
	}
	if _, err := New("http://127.0.0.1:8080"); err != nil {
		t.Fatalf("loopback HTTP should be accepted for tests: %v", err)
	}

	invalid := []string{
		"", "example.com", "ftp://example.com", "http://example.com",
		"https://user:" + ("pass" + "word") + "@example.com", "https://example.com/base",
		"https://example.com?x=1", "https://example.com?", "https://example.com/#fragment",
		"https://example.com:0", "https://example.com:65536", "https://example.com\n",
	}
	for _, origin := range invalid {
		t.Run(origin, func(t *testing.T) {
			if _, err := New(origin); err == nil {
				t.Fatalf("New(%q) should fail", origin)
			}
		})
	}
}

func TestBusinessErrorsUseMessageAndCamelCaseTrace(t *testing.T) {
	gateway := testGateway(t, func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(t, w, http.StatusOK, map[string]any{
			"code": 1002, "status": "error", "message": "bad credentials",
			"traceId": "trace-123", "details": map[string]any{"password": "do-not-expose"},
		})
	})
	_, err := gateway.Login(context.Background(), member.LoginInput{Identifier: "u", Password: "do-not-expose"})
	gatewayErr := requireKind(t, err, ports.KindBusiness)
	if gatewayErr.Code != 1002 || gatewayErr.Message != "bad credentials" || gatewayErr.TraceID != "trace-123" {
		t.Fatalf("business error = %+v", gatewayErr)
	}
	assertSafeError(t, err, "do-not-expose")
}

func TestBusinessErrorEmptyMessageUsesFallback(t *testing.T) {
	gateway := testGateway(t, func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(t, w, http.StatusOK, map[string]any{"code": 1001, "message": "  "})
	})
	_, err := gateway.Login(context.Background(), member.LoginInput{})
	gatewayErr := requireKind(t, err, ports.KindBusiness)
	if gatewayErr.Message != "网关拒绝请求" {
		t.Fatalf("message = %q", gatewayErr.Message)
	}
}

func TestAuthenticationBusinessCodes(t *testing.T) {
	for _, code := range []int{5003, 5004, 5005} {
		t.Run(strconv.Itoa(code), func(t *testing.T) {
			gateway := testGateway(t, func(w http.ResponseWriter, _ *http.Request) {
				writeJSON(t, w, http.StatusOK, map[string]any{"code": code, "message": "expired", "traceId": "t"})
			})
			_, err := gateway.Me(authContext("access"))
			gatewayErr := requireKind(t, err, ports.KindUnauthenticated)
			if gatewayErr.Code != code || !errors.Is(err, ports.ErrUnauthenticated) {
				t.Fatalf("unauthenticated error = %+v", gatewayErr)
			}
		})
	}
}

func TestMalformedSuccessAndRouteErrorsAreSafe(t *testing.T) {
	cases := []string{
		`{}`,
		`{"message":"missing code"}`,
		`{"code":0,"status":"error","data":{"token":"a","refreshToken":"b"}}`,
		`{"code":0,"data":null}`,
		`{"code":0,"data":{}}`,
		`{"code":0,"data":{"token":"a","refreshToken":"b"},"unknown":"secret-body"}`,
		`{"code":0,"data":{"token":"a","refreshToken":"b"}} {"code":0}`,
	}
	for _, body := range cases {
		t.Run(body, func(t *testing.T) {
			gateway := testGateway(t, func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte(body))
			})
			_, err := gateway.Login(context.Background(), member.LoginInput{Password: "request-secret"})
			requireKind(t, err, ports.KindUnavailable)
			assertSafeError(t, err, "secret-body", "request-secret")
		})
	}

	gateway := testGateway(t, func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(t, w, http.StatusNotFound, map[string]any{"message": "secret-body", "details": "token"})
	})
	_, err := gateway.Login(context.Background(), member.LoginInput{})
	requireKind(t, err, ports.KindUnavailable)
	assertSafeError(t, err, "secret-body", "token")
	// 非 2xx 归为「状态」原因：主文案带状态码，技术细节为 "HTTP <status>"，
	// 与网络传输失败、响应解码失败区分开。
	var e *ports.Error
	if !errors.As(err, &e) || e.Reason != ports.UnavailableReasonStatus || e.HTTPStatus != http.StatusNotFound {
		t.Fatalf("non-2xx must be a status error, got %+v", e)
	}
	if msg := ports.ErrorMessage(err); !strings.Contains(msg, "404") {
		t.Fatalf("status error message must carry the status code, got %q", msg)
	}
	if detail := ports.ErrorDetail(err); detail != "HTTP 404" {
		t.Fatalf("status error detail = %q, want HTTP 404", detail)
	}
}

func TestRateLimitEnvelopeIsBusiness(t *testing.T) {
	gateway := testGateway(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Retry-After", "60")
		writeJSON(t, w, http.StatusTooManyRequests, map[string]any{
			"code": 429, "status": "error", "message": "slow down", "traceId": "rate-trace",
		})
	})
	_, err := gateway.Login(context.Background(), member.LoginInput{})
	gatewayErr := requireKind(t, err, ports.KindBusiness)
	if gatewayErr.Code != 429 || gatewayErr.Message != "slow down" || gatewayErr.TraceID != "rate-trace" {
		t.Fatalf("rate limit error = %+v", gatewayErr)
	}
}

func TestRedirectsAreNotFollowed(t *testing.T) {
	var redirected atomic.Int32
	gateway := testGateway(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/landing" {
			redirected.Add(1)
			writeMessageSuccess(t, w)
			return
		}
		w.Header().Set("Location", "/landing")
		w.WriteHeader(http.StatusFound)
	})
	_, err := gateway.Login(context.Background(), member.LoginInput{})
	requireKind(t, err, ports.KindUnavailable)
	if redirected.Load() != 0 {
		t.Fatal("adapter followed a redirect")
	}
}

func TestMutationTimeoutIsNotRetried(t *testing.T) {
	var calls atomic.Int32
	entered := make(chan struct{}, 1)
	gateway := testGateway(t, func(_ http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		entered <- struct{}{}
		select {
		case <-r.Context().Done():
		case <-time.After(2 * time.Second):
		}
	})
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	_, err := gateway.Login(ctx, member.LoginInput{Identifier: "user", Password: "password"})
	requireKind(t, err, ports.KindUnavailable)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("timeout cause not preserved: %v", err)
	}
	if calls.Load() != 1 {
		t.Fatalf("mutation calls = %d, want 1", calls.Load())
	}
	select {
	case <-entered:
	default:
		t.Fatal("request never reached the server")
	}
}

func TestRequestAndResponseBodiesAreBounded(t *testing.T) {
	t.Run("request", func(t *testing.T) {
		var calls atomic.Int32
		gateway := testGateway(t, func(w http.ResponseWriter, _ *http.Request) {
			calls.Add(1)
			writeSuccess(t, w, map[string]any{})
		})
		_, _, err := gateway.Create(context.Background(), apikey.CreateInput{Description: strings.Repeat("x", maxRequestBytes)})
		requireKind(t, err, ports.KindUnavailable)
		if calls.Load() != 0 {
			t.Fatal("oversized request was sent")
		}
	})

	t.Run("response", func(t *testing.T) {
		gateway := testGateway(t, func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write(bytes.Repeat([]byte("x"), maxResponseBytes+1))
		})
		_, err := gateway.Login(context.Background(), member.LoginInput{})
		requireKind(t, err, ports.KindUnavailable)
	})
}

func TestTransportFailureDoesNotExposeCause(t *testing.T) {
	gateway, err := New(DefaultOrigin)
	if err != nil {
		t.Fatal(err)
	}
	gateway.client = &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		return nil, errors.New("raw credential=secret-credential token=raw-token")
	})}
	_, err = gateway.Login(authContext("secret-token"), member.LoginInput{Password: "secret-credential"})
	requireKind(t, err, ports.KindUnavailable)
	assertSafeError(t, err, "secret-credential", "secret-token", "raw credential")
}
