package gatewayhttp

import (
	"context"
	"fmt"
	"net/http"
	"reflect"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"flow-router/internal/domain/apikey"
	"flow-router/internal/ports"
)

func apiKeyFixture(id string) map[string]any {
	return map[string]any{
		"keyId": id, "name": "name-" + id, "description": "desc", "keyPrefix": "fk-ab****",
		"creditLimit": nil, "creditUsed": "0", "expireAt": "2099-12-01T00:00:00Z", "status": "active",
		"lastUsedAt": nil, "createdAt": "2026-01-01T00:00:00Z", "platformGroupIds": []string{"grp1"},
	}
}

func TestAPIKeyListPaginatesToTotal(t *testing.T) {
	var calls atomic.Int32
	gateway := testGateway(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Method != "GET" || r.URL.Path != "/api/v1/apikey/list" || r.Header.Get("Authorization") != "Bearer keys-access" {
			t.Errorf("list request = %s %s auth=%q", r.Method, r.URL.String(), r.Header.Get("Authorization"))
		}
		page, _ := strconv.Atoi(r.URL.Query().Get("currentPage"))
		size, _ := strconv.Atoi(r.URL.Query().Get("pageSize"))
		if size != apiKeyPageSize || page < 1 || page > 3 {
			t.Errorf("list page/size = %d/%d", page, size)
		}
		items := make([]any, 0)
		start := (page - 1) * size
		for i := start; i < 205 && i < start+size; i++ {
			items = append(items, apiKeyFixture(fmt.Sprintf("key-%03d", i)))
		}
		writePage(t, w, items, 205, page, size)
	})
	keys, err := gateway.List(authContext("keys-access"))
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(keys) != 205 || calls.Load() != 3 {
		t.Fatalf("keys/calls = %d/%d", len(keys), calls.Load())
	}
	if keys[0].KeyID != "key-000" || keys[204].KeyID != "key-204" || !reflect.DeepEqual(keys[0].PlatformGroupIDs, []string{"grp1"}) {
		t.Fatalf("mapped keys = %+v ... %+v", keys[0], keys[204])
	}
}

func TestAPIKeyListEmptyTotalStopsAfterOnePage(t *testing.T) {
	var calls atomic.Int32
	gateway := testGateway(t, func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		writePage(t, w, []any{}, 0, 1, apiKeyPageSize)
	})
	keys, err := gateway.List(context.Background())
	if err != nil || keys == nil || len(keys) != 0 || calls.Load() != 1 {
		t.Fatalf("List = %#v, %v, calls=%d", keys, err, calls.Load())
	}
}

func TestAPIKeyListRejectsInconsistentFirstPage(t *testing.T) {
	one := `{"keyId":"key1","name":"n","description":"","keyPrefix":"fk-x","creditLimit":null,"creditUsed":"0","expireAt":"2099-12-01T00:00:00Z","status":"active","lastUsedAt":null,"createdAt":"2026-01-01T00:00:00Z","platformGroupIds":[]}`
	cases := []string{
		fmt.Sprintf(`{"code":0,"data":[%s],"total":1,"currentPage":2,"pageSize":100}`, one),
		fmt.Sprintf(`{"code":0,"data":[%s],"total":1,"currentPage":1,"pageSize":99}`, one),
		`{"code":0,"data":[],"total":10001,"currentPage":1,"pageSize":100}`,
		fmt.Sprintf(`{"code":0,"data":[%s],"total":2,"currentPage":1,"pageSize":100}`, one),
		fmt.Sprintf(`{"code":0,"data":[%s,%s],"total":1,"currentPage":1,"pageSize":100}`, one, one),
		`{"code":0,"data":{},"total":0,"currentPage":1,"pageSize":100}`,
	}
	for _, body := range cases {
		t.Run(body, func(t *testing.T) {
			gateway := testGateway(t, func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte(body))
			})
			_, err := gateway.List(context.Background())
			requireKind(t, err, ports.KindUnavailable)
		})
	}
}

func TestAPIKeyListRejectsChangingTotalAndDuplicatesAcrossPages(t *testing.T) {
	for _, testCase := range []string{"changing total", "duplicate"} {
		t.Run(testCase, func(t *testing.T) {
			gateway := testGateway(t, func(w http.ResponseWriter, r *http.Request) {
				page, _ := strconv.Atoi(r.URL.Query().Get("currentPage"))
				if page == 1 {
					items := make([]any, apiKeyPageSize)
					for i := range items {
						items[i] = apiKeyFixture(fmt.Sprintf("key-%03d", i))
					}
					writePage(t, w, items, 101, page, apiKeyPageSize)
					return
				}
				if testCase == "changing total" {
					writePage(t, w, []any{apiKeyFixture("last")}, 102, page, apiKeyPageSize)
					return
				}
				writePage(t, w, []any{apiKeyFixture("key-000")}, 101, page, apiKeyPageSize)
			})
			_, err := gateway.List(context.Background())
			requireKind(t, err, ports.KindUnavailable)
		})
	}
}

func TestAPIKeyCreateMappingAndOneTimeSecret(t *testing.T) {
	const plaintext = "fk-one-time-secret"
	gateway := testGateway(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.URL.Path != "/api/v1/apikey/create" || r.Header.Get("Authorization") != "Bearer create-access" {
			t.Errorf("create request = %s %s auth=%q", r.Method, r.URL.String(), r.Header.Get("Authorization"))
		}
		body := decodeObject(t, r)
		want := map[string]any{
			"name": "created", "description": "desc", "platformGroupIds": []any{"grp1", "grp2"},
		}
		if !reflect.DeepEqual(body, want) {
			t.Errorf("create body = %#v, want %#v", body, want)
		}
		response := apiKeyFixture("key-created")
		response["platformGroupIds"] = []string{"grp1", "grp2"}
		response["apiKey"] = plaintext
		writeSuccess(t, w, response)
	})
	key, secret, err := gateway.Create(authContext("create-access"), apikey.CreateInput{
		Name: "created", Description: "desc", PlatformGroupIDs: []string{"grp1", "grp2"},
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if secret != plaintext || key.KeyID != "key-created" || key.KeyPrefix == plaintext || !reflect.DeepEqual(key.PlatformGroupIDs, []string{"grp1", "grp2"}) {
		t.Fatalf("Create result = %+v, %q", key, secret)
	}
}

func TestAPIKeyListNeverAcceptsCreateOnlySecret(t *testing.T) {
	item := apiKeyFixture("key1")
	item["apiKey"] = "fk-must-not-return"
	gateway := testGateway(t, func(w http.ResponseWriter, _ *http.Request) {
		writePage(t, w, []any{item}, 1, 1, apiKeyPageSize)
	})
	_, err := gateway.List(context.Background())
	requireKind(t, err, ports.KindUnavailable)
	assertSafeError(t, err, "fk-must-not-return")
}

func TestAPIKeyUpdatePreservesOmittedAndEmptyGroups(t *testing.T) {
	bodies := make([]map[string]any, 0, 2)
	gateway := testGateway(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "PUT" || r.URL.Path != "/api/v1/apikey/update/key1" || r.Header.Get("Authorization") != "Bearer update-access" {
			t.Errorf("update request = %s %s auth=%q", r.Method, r.URL.String(), r.Header.Get("Authorization"))
		}
		bodies = append(bodies, decodeObject(t, r))
		writeMessageSuccess(t, w)
	})
	ctx := authContext("update-access")
	if err := gateway.Update(ctx, "key1", apikey.UpdateInput{}); err != nil {
		t.Fatalf("empty Update: %v", err)
	}
	empty := ""
	groups := []string{}
	if err := gateway.Update(ctx, "key1", apikey.UpdateInput{
		Name: &empty, Description: &empty, CreditLimit: &empty, ExpireAt: &empty, PlatformGroupIDs: &groups,
	}); err != nil {
		t.Fatalf("explicit-empty Update: %v", err)
	}
	if len(bodies) != 2 || len(bodies[0]) != 0 {
		t.Fatalf("omitted update body = %#v", bodies)
	}
	want := map[string]any{
		"name": "", "description": "", "creditLimit": "", "expireAt": "", "platformGroupIds": []any{},
	}
	if !reflect.DeepEqual(bodies[1], want) {
		t.Fatalf("explicit-empty body = %#v, want %#v", bodies[1], want)
	}
}

func TestAPIKeyRevokeAndDeleteEscapePathIDs(t *testing.T) {
	gateway := testGateway(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer mutation-access" {
			t.Errorf("mutation auth = %q", r.Header.Get("Authorization"))
		}
		switch {
		case r.Method == "POST" && r.URL.EscapedPath() == "/api/v1/apikey/revoke/key%2Fid":
			writeMessageSuccess(t, w)
		case r.Method == "DELETE" && r.URL.EscapedPath() == "/api/v1/apikey/key%2Fid":
			writeMessageSuccess(t, w)
		default:
			t.Errorf("mutation request = %s %s", r.Method, r.URL.EscapedPath())
			writeJSON(t, w, http.StatusNotFound, map[string]any{"code": 404, "message": "not found"})
		}
	})
	ctx := authContext("mutation-access")
	if err := gateway.Revoke(ctx, "key/id"); err != nil {
		t.Fatalf("Revoke: %v", err)
	}
	if err := gateway.Delete(ctx, "key/id"); err != nil {
		t.Fatalf("Delete: %v", err)
	}
}

func TestAPIKeyResponsesRequireCompleteFields(t *testing.T) {
	gateway := testGateway(t, func(w http.ResponseWriter, _ *http.Request) {
		writeSuccess(t, w, map[string]any{
			"keyId": "key1", "name": "n", "keyPrefix": "fk-x", "expireAt": "2099-12-01T00:00:00Z",
			"status": "active", "createdAt": "2026-01-01T00:00:00Z",
		})
	})
	_, _, err := gateway.Create(context.Background(), apikey.CreateInput{})
	requireKind(t, err, ports.KindUnavailable)

	gateway = testGateway(t, func(w http.ResponseWriter, _ *http.Request) {
		item := apiKeyFixture("key1")
		writeSuccess(t, w, item)
	})
	_, _, err = gateway.Create(context.Background(), apikey.CreateInput{})
	if err == nil || strings.Contains(err.Error(), "fk-secret") {
		t.Fatalf("missing/unsafe create result error = %v", err)
	}
}
