package gatewayhttp

import (
	"context"
	"net/http"
	"testing"

	"flow-router/internal/ports"
)

func TestModelsMappingAndBearer(t *testing.T) {
	gateway := testGateway(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.URL.Path != "/v1/models" || r.Header.Get("Authorization") != "Bearer model-access" {
			t.Errorf("models request = %s %s auth=%q", r.Method, r.URL.String(), r.Header.Get("Authorization"))
		}
		writeSuccess(t, w, []any{map[string]any{
			"modelKey": "model-a", "modelName": "Model A", "supportsReasoning": true,
			"supportsVision": false, "supportsToolCall": true, "reasoningConfig": map[string]any{"effort": "high"},
			"contextWindow": 128000, "maxOutputTokens": 8192,
			"protocols": []any{map[string]any{"protocolType": "openai", "apiFormat": "chat_completions"}},
			"groups": []any{map[string]any{
				"platformGroupId": "grp1", "groupCode": "group", "groupName": "Group", "billingMode": "flat",
				"tiers": []any{map[string]any{
					"minContextTokens": 0, "maxContextTokens": nil, "creditInput": "1", "creditOutput": "2",
					"creditCacheRead": "0.5", "creditCacheWrite": "1.5",
				}},
			}},
		}})
	})
	models, err := gateway.Models(authContext("model-access"))
	if err != nil {
		t.Fatalf("Models: %v", err)
	}
	if len(models) != 1 || models[0].ModelKey != "model-a" || !models[0].SupportsToolCall || len(models[0].Protocols) != 1 || len(models[0].Groups) != 1 {
		t.Fatalf("models = %+v", models)
	}
	if models[0].ReasoningConfig["effort"] != "high" || models[0].Groups[0].Tiers[0].CreditInput != "1" {
		t.Fatalf("model detail = %+v", models[0])
	}
}

func TestModelsNativeHTTP401IsUnauthenticated(t *testing.T) {
	gateway := testGateway(t, func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(t, w, http.StatusUnauthorized, map[string]any{
			"error": map[string]any{"message": "access token expired", "type": "authentication_error", "code": "authentication_error"},
		})
	})
	_, err := gateway.Models(authContext("expired"))
	gatewayErr := requireKind(t, err, ports.KindUnauthenticated)
	if gatewayErr.Code != 401 || gatewayErr.Message != "access token expired" {
		t.Fatalf("401 error = %+v", gatewayErr)
	}
}

func TestModelsNativeRateLimitAndOtherStatuses(t *testing.T) {
	t.Run("rate limit", func(t *testing.T) {
		gateway := testGateway(t, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Retry-After", "60")
			writeJSON(t, w, http.StatusTooManyRequests, map[string]any{
				"error": map[string]any{"message": "too many requests", "type": "rate_limit_error", "code": "rate_limit_exceeded"},
			})
		})
		_, err := gateway.Models(context.Background())
		gatewayErr := requireKind(t, err, ports.KindBusiness)
		if gatewayErr.Code != 429 || gatewayErr.Message != "too many requests" {
			t.Fatalf("429 error = %+v", gatewayErr)
		}
	})

	t.Run("rate limit without message", func(t *testing.T) {
		gateway := testGateway(t, func(w http.ResponseWriter, _ *http.Request) {
			writeJSON(t, w, http.StatusTooManyRequests, map[string]any{"error": map[string]any{"type": "rate_limit_error"}})
		})
		_, err := gateway.Models(context.Background())
		requireKind(t, err, ports.KindUnavailable)
	})

	t.Run("server error body is not exposed", func(t *testing.T) {
		gateway := testGateway(t, func(w http.ResponseWriter, _ *http.Request) {
			writeJSON(t, w, http.StatusInternalServerError, map[string]any{"error": map[string]any{"message": "secret upstream detail"}})
		})
		_, err := gateway.Models(context.Background())
		requireKind(t, err, ports.KindUnavailable)
		assertSafeError(t, err, "secret upstream detail")
	})
}

func TestModelsEnvelopeErrorsAndMalformedData(t *testing.T) {
	t.Run("business authentication code", func(t *testing.T) {
		gateway := testGateway(t, func(w http.ResponseWriter, _ *http.Request) {
			writeJSON(t, w, http.StatusOK, map[string]any{"code": 5005, "message": "expired", "traceId": "trace"})
		})
		_, err := gateway.Models(context.Background())
		requireKind(t, err, ports.KindUnauthenticated)
	})

	for _, body := range []string{
		`{"code":0,"message":"ok"}`,
		`{"code":0,"data":null}`,
		`{"code":0,"data":{}}`,
		`{"code":0,"data":[{"modelKey":"m"}]}`,
		`{"code":0,"data":[{"modelKey":"m","modelName":"M","protocols":[{"protocolType":"openai"}]}]}`,
	} {
		t.Run(body, func(t *testing.T) {
			gateway := testGateway(t, func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte(body))
			})
			_, err := gateway.Models(context.Background())
			requireKind(t, err, ports.KindUnavailable)
		})
	}
}
