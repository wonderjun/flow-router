package gatewayhttp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"

	"flow-router/internal/ports"
)

const (
	defaultTimeout   = 30 * time.Second
	maxRequestBytes  = 1 << 20
	maxResponseBytes = 4 << 20
)

type gatewayResponse struct {
	status int
	body   []byte
}

func newBoundClient() *http.Client {
	return &http.Client{
		Timeout: defaultTimeout,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

func (g *Gateway) send(ctx context.Context, spec requestSpec) (*gatewayResponse, error) {
	if ctx == nil {
		return nil, unavailable("gateway request context is nil")
	}
	body, err := encodeRequestBody(spec.body)
	if err != nil {
		return nil, err
	}
	requestCtx, cancel := context.WithTimeout(ctx, defaultTimeout)
	defer cancel()

	u := *g.origin
	u.Path = spec.path
	u.RawPath = spec.rawPath
	u.RawQuery = spec.query.Encode()
	req, err := http.NewRequestWithContext(requestCtx, spec.method, u.String(), bytes.NewReader(body))
	if err != nil {
		return nil, unavailable("could not construct gateway request")
	}
	req.Header.Set("Accept", "application/json")
	if len(body) != 0 {
		req.Header.Set("Content-Type", "application/json")
	}
	if spec.authenticated {
		if token := ports.AccessTokenFrom(ctx); token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
	}

	resp, err := g.client.Do(req)
	if err != nil {
		return nil, ports.NewUnavailableError(safeTransportCause(requestCtx, err))
	}
	defer resp.Body.Close()
	payload, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes+1))
	if err != nil {
		return nil, ports.NewUnavailableError(safeTransportCause(requestCtx, err))
	}
	if len(payload) > maxResponseBytes {
		return nil, unavailable("gateway response exceeded the size limit")
	}
	return &gatewayResponse{status: resp.StatusCode, body: payload}, nil
}

func encodeRequestBody(value any) ([]byte, error) {
	if value == nil {
		return nil, nil
	}
	payload, err := json.Marshal(value)
	if err != nil {
		return nil, unavailable("could not encode gateway request")
	}
	if len(payload) > maxRequestBytes {
		return nil, unavailable("gateway request exceeded the size limit")
	}
	return payload, nil
}

func safeTransportCause(ctx context.Context, _ error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return errors.New("gateway transport failed")
}

// unavailable 把网关响应无法按契约解码/校验的原因包成不可用错误；网络传输
// 失败与非 2xx 分别用 ports.NewUnavailableError / ports.NewStatusError。
func unavailable(reason string) error {
	return ports.NewProtocolError(reason)
}

func intQuery(values map[string]int) url.Values {
	out := make(url.Values, len(values))
	for key, value := range values {
		out.Set(key, fmt.Sprintf("%d", value))
	}
	return out
}

func isJSONNull(payload []byte) bool {
	return bytes.Equal(bytes.TrimSpace(payload), []byte("null"))
}
