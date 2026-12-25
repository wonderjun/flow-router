package gatewayhttp

import (
	"context"
	"net/http"
	"testing"

	"flow-router/internal/domain/billing"
	"flow-router/internal/ports"
)

func TestBillingEndpointMapping(t *testing.T) {
	gateway := testGateway(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/billing/balance":
			if r.Method != "GET" || r.Header.Get("Authorization") != "Bearer billing-access" {
				t.Errorf("balance method/auth = %s/%q", r.Method, r.Header.Get("Authorization"))
			}
			writeSuccess(t, w, map[string]any{
				"balance": "12.5",
				"subscription": map[string]any{
					"subId": "s1", "planId": "p1", "planCode": "lite", "planName": "Lite",
					"startAt": "2026-01-01 00:00:00", "expireAt": "2026-02-01 00:00:00",
				},
				"entitlement": map[string]any{
					"planCode": "lite", "isTrial": false, "expireAt": "2026-02-01T00:00:00Z",
					"features": map[string]any{"image_gen": true}, "limits": map[string]any{"rpm": 60},
				},
				"grants": []any{map[string]any{
					"grantId": "g1", "sourceType": "register", "creditsGranted": "20", "creditsRemaining": "12.5",
					"grantedAt": "2026-01-01T00:00:00Z", "expireAt": nil,
				}},
			})
		case "/api/v1/billing/credits":
			if r.Header.Get("Authorization") != "Bearer billing-access" {
				t.Errorf("credits auth = %q", r.Header.Get("Authorization"))
			}
			writeSuccess(t, w, map[string]any{
				"balance": "12.5", "totalCredits": "100", "usedCredits": "87.5", "lifetimeGrantedCredits": "150",
			})
		case "/api/v1/billing/plans":
			assertPublicGet(t, r)
			writeSuccess(t, w, []any{map[string]any{
				"planId": "p1", "planCode": "lite", "planName": "Lite", "priceCents": 990, "feeCents": 59,
				"creditsPerCycle": "100", "description": "desc", "features": []string{"feature"},
				"entitlement": map[string]any{"features": map[string]any{}, "limits": map[string]any{"rpm": 60}},
				"recommended": true, "status": "active", "sortOrder": 1,
			}})
		case "/api/v1/billing/packs":
			assertPublicGet(t, r)
			writeSuccess(t, w, []any{map[string]any{
				"packId": "pack1", "packName": "Pack", "credits": "50", "priceCents": 500, "feeCents": 30, "status": "active", "sortOrder": 1,
			}})
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
			writeJSON(t, w, http.StatusNotFound, map[string]any{"code": 404, "message": "not found"})
		}
	})
	ctx := authContext("billing-access")
	balance, err := gateway.Balance(ctx)
	if err != nil || balance.Balance != "12.5" || balance.Subscription == nil || !balance.Entitlement.Features["image_gen"] || len(balance.Grants) != 1 {
		t.Fatalf("Balance = %+v, %v", balance, err)
	}
	summary, err := gateway.Credits(ctx)
	if err != nil || summary.TotalCredits != "100" || summary.LifetimeGrantedCredits != "150" {
		t.Fatalf("Credits = %+v, %v", summary, err)
	}
	plans, err := gateway.Plans(ctx)
	if err != nil || len(plans) != 1 || plans[0].PlanCode != "lite" || plans[0].FeeCents != 59 {
		t.Fatalf("Plans = %+v, %v", plans, err)
	}
	packs, err := gateway.Packs(ctx)
	if err != nil || len(packs) != 1 || packs[0].Credits != "50" || packs[0].FeeCents != 30 {
		t.Fatalf("Packs = %+v, %v", packs, err)
	}
}

func assertPublicGet(t *testing.T, r *http.Request) {
	t.Helper()
	if r.Method != "GET" || r.Header.Get("Authorization") != "" {
		t.Errorf("public endpoint method/auth = %s/%q", r.Method, r.Header.Get("Authorization"))
	}
}

func TestUsageMappingUsesEffectiveResponsePagination(t *testing.T) {
	const start = "2026-01-02T03:04:05+08:00"
	const end = "2026-01-03T03:04:05+08:00"
	gateway := testGateway(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/billing/usage" || r.Method != "GET" || r.Header.Get("Authorization") != "Bearer usage-access" {
			t.Errorf("usage request = %s %s auth=%q", r.Method, r.URL.String(), r.Header.Get("Authorization"))
		}
		values := r.URL.Query()
		if values.Get("currentPage") != "0" || values.Get("pageSize") != "1000" || values.Get("startTime") != start || values.Get("endTime") != end {
			t.Errorf("usage query = %v", values)
		}
		writePage(t, w, []any{
			map[string]any{
				"requestId": "r1", "modelId": "m1", "modelName": "Model", "modelKey": "model-key",
				"requestAt": "2026-01-02T00:00:00Z", "latencyMs": 42, "status": "success", "stream": false,
				"inputTokens": 10, "outputTokens": 20, "cacheReadTokens": 0, "cacheWriteTokens": 0,
				"creditsTotal": "1.5", "billedCredits": "1.5", "platformGroupId": "grp1", "platformGroupName": "Group",
				"source": "flow_client", "apiKeyId": "", "serviceType": "llm", "serviceTypeLabel": "LLM",
				"upstreamCredits": 0, "settlementStatus": "settled",
			},
			map[string]any{
				"requestId": "r2", "modelId": "provider-1", "modelName": "", "modelKey": "",
				"requestAt": "2026-01-02T00:05:00Z", "latencyMs": 12, "status": "success", "stream": false,
				"inputTokens": 0, "outputTokens": 0, "cacheReadTokens": 0, "cacheWriteTokens": 0,
				"creditsTotal": "0.2", "billedCredits": "0.2", "platformGroupId": "grp1", "platformGroupName": "Group",
				"source": "api_key", "apiKeyId": "key-1", "serviceType": "web_search", "serviceTypeLabel": "网络搜索",
				"upstreamCredits": 1, "settlementStatus": "settled",
			},
		}, 2, 1, 100)
	})
	page, err := gateway.Usage(authContext("usage-access"), billing.UsageQuery{
		CurrentPage: 0, PageSize: 1000, StartTime: start, EndTime: end,
	})
	if err != nil {
		t.Fatalf("Usage: %v", err)
	}
	if page.Total != 2 || page.CurrentPage != 1 || page.PageSize != 100 || len(page.Items) != 2 {
		t.Fatalf("page = %+v", page)
	}
	item := page.Items[0]
	if item.RequestID != "r1" || item.ModelKey != "model-key" || item.LatencyMs != 42 || item.CreditsTotal != "1.5" || item.RequestAt.IsZero() {
		t.Fatalf("usage item = %+v", item)
	}
	web := page.Items[1]
	if web.RequestID != "r2" || web.ModelKey != "" || web.ServiceType != billing.ServiceTypeWebSearch {
		t.Fatalf("web usage with absent model enrichment should remain valid: %+v", web)
	}
}

func TestUsageRejectsWrongPageShapes(t *testing.T) {
	cases := []string{
		`{"code":0,"data":{},"total":0,"currentPage":1,"pageSize":100}`,
		`{"code":0,"data":[],"currentPage":1,"pageSize":100}`,
		`{"code":0,"data":[],"total":0,"currentPage":2,"pageSize":100}`,
		`{"code":0,"data":[],"total":0,"currentPage":1,"pageSize":101}`,
		`{"code":0,"data":[],"total":1,"currentPage":1,"pageSize":100}`,
		`{"code":0,"data":[{"requestId":"r1"}],"total":1,"currentPage":1,"pageSize":100}`,
	}
	for _, body := range cases {
		t.Run(body, func(t *testing.T) {
			gateway := testGateway(t, func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte(body))
			})
			_, err := gateway.Usage(authContext("access"), billing.UsageQuery{CurrentPage: 1, PageSize: 100})
			requireKind(t, err, ports.KindUnavailable)
		})
	}
}

func TestBillingRequiredFields(t *testing.T) {
	tests := []struct {
		name string
		body string
		call func(*Gateway) error
	}{
		{"balance entitlement", `{"code":0,"data":{"balance":"0"}}`, func(g *Gateway) error {
			_, err := g.Balance(context.Background())
			return err
		}},
		{"credits summary", `{"code":0,"data":{"balance":"0","totalCredits":"0","usedCredits":"0"}}`, func(g *Gateway) error {
			_, err := g.Credits(context.Background())
			return err
		}},
		{"null plans", `{"code":0,"data":null}`, func(g *Gateway) error {
			_, err := g.Plans(context.Background())
			return err
		}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			gateway := testGateway(t, func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte(tc.body))
			})
			requireKind(t, tc.call(gateway), ports.KindUnavailable)
		})
	}
}

func TestUsageTimeMapping(t *testing.T) {
	gateway := testGateway(t, func(w http.ResponseWriter, _ *http.Request) {
		writePage(t, w, []any{}, 0, 1, 20)
	})
	page, err := gateway.Usage(context.Background(), billing.UsageQuery{})
	if err != nil || page.CurrentPage != 1 || page.PageSize != 20 {
		t.Fatalf("default usage page = %+v, %v", page, err)
	}
	if page.Items == nil || len(page.Items) != 0 {
		t.Fatalf("empty page items = %#v", page.Items)
	}
}
