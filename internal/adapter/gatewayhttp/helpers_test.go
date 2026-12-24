package gatewayhttp

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"flow-router/internal/ports"
)

func testGateway(t *testing.T, handler http.HandlerFunc) *Gateway {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	gateway, err := New(server.URL)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return gateway
}

func writeJSON(t *testing.T, w http.ResponseWriter, status int, value any) {
	t.Helper()
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(value); err != nil {
		t.Errorf("encode response: %v", err)
	}
}

func writeSuccess(t *testing.T, w http.ResponseWriter, data any) {
	t.Helper()
	writeJSON(t, w, http.StatusOK, map[string]any{
		"code": 0, "status": "success", "message": "ok", "data": data,
	})
}

func writeMessageSuccess(t *testing.T, w http.ResponseWriter) {
	t.Helper()
	writeJSON(t, w, http.StatusOK, map[string]any{
		"code": 0, "status": "success", "message": "done",
	})
}

func writePage(t *testing.T, w http.ResponseWriter, data any, total, page, size int) {
	t.Helper()
	writeJSON(t, w, http.StatusOK, map[string]any{
		"code": 0, "status": "success", "message": "ok", "data": data,
		"total": total, "currentPage": page, "pageSize": size,
	})
}

func decodeObject(t *testing.T, r *http.Request) map[string]any {
	t.Helper()
	var value map[string]any
	if err := json.NewDecoder(r.Body).Decode(&value); err != nil {
		t.Errorf("decode request: %v", err)
	}
	return value
}

func authContext(token string) context.Context {
	return ports.WithAccessToken(context.Background(), token)
}

func requireKind(t *testing.T, err error, kind ports.ErrorKind) *ports.Error {
	t.Helper()
	if err == nil {
		t.Fatal("expected error")
	}
	var gatewayErr *ports.Error
	if !errors.As(err, &gatewayErr) {
		t.Fatalf("error type = %T, want *ports.Error: %v", err, err)
	}
	if gatewayErr.Kind != kind {
		t.Fatalf("error kind = %v, want %v: %v", gatewayErr.Kind, kind, err)
	}
	return gatewayErr
}

func assertSafeError(t *testing.T, err error, secrets ...string) {
	t.Helper()
	if err == nil {
		t.Fatal("expected error")
	}
	for _, secret := range secrets {
		if strings.Contains(err.Error(), secret) {
			t.Fatalf("error exposed sensitive value %q: %v", secret, err)
		}
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (fn roundTripFunc) RoundTrip(request *http.Request) (*http.Response, error) {
	return fn(request)
}
