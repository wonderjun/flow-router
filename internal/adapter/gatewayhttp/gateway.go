// Package gatewayhttp implements ports.Gateway over the flow-gateway HTTP API.
// It only transports requests: token refresh and retry policy belong to app.
package gatewayhttp

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"flow-router/internal/ports"
)

// DefaultOrigin is the production flow-gateway origin.
const DefaultOrigin = "https://api.wangjun.fun"

// Gateway is the production gateway transport. It is safe for concurrent use.
type Gateway struct {
	origin *url.URL
	client httpClient
}

var _ ports.Gateway = (*Gateway)(nil)

// httpClient is the subset of http.Client used by the adapter. Keeping this
// small makes the no-redirect and deadline policies explicit.
type httpClient interface {
	Do(*http.Request) (*http.Response, error)
}

type requestSpec struct {
	method        string
	path          string
	rawPath       string
	query         url.Values
	body          any
	authenticated bool
}

// New validates a root gateway origin and constructs a bounded HTTP adapter.
// HTTP is accepted only on loopback hosts for httptest and local development.
func New(origin string) (*Gateway, error) {
	u, err := parseOrigin(origin)
	if err != nil {
		return nil, err
	}
	return &Gateway{origin: u, client: newBoundClient()}, nil
}

var errInvalidOrigin = errors.New("invalid gateway origin")

func parseOrigin(raw string) (*url.URL, error) {
	if raw == "" || strings.ContainsAny(raw, "\r\n\t #") {
		return nil, errInvalidOrigin
	}
	u, err := url.Parse(raw)
	if err != nil || !u.IsAbs() || u.Opaque != "" || u.Host == "" || u.User != nil {
		return nil, errInvalidOrigin
	}
	if u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || strings.Contains(raw, "#") {
		return nil, errInvalidOrigin
	}
	if u.Path != "" && u.Path != "/" {
		return nil, errInvalidOrigin
	}
	if u.RawPath != "" && u.RawPath != "/" {
		return nil, errInvalidOrigin
	}
	if port := u.Port(); port != "" {
		n, err := strconv.Atoi(port)
		if err != nil || n < 1 || n > 65535 {
			return nil, errInvalidOrigin
		}
	}
	switch strings.ToLower(u.Scheme) {
	case "https":
	case "http":
		if !isLoopbackHost(u.Hostname()) {
			return nil, errInvalidOrigin
		}
	default:
		return nil, errInvalidOrigin
	}
	u.Scheme = strings.ToLower(u.Scheme)
	u.Path = ""
	u.RawPath = ""
	return u, nil
}

func isLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func endpoint(prefix, id string) (path, rawPath string, err error) {
	if id == "" || strings.ContainsRune(id, '\x00') {
		return "", "", errors.New("invalid gateway resource id")
	}
	escaped := url.PathEscape(id)
	if escaped == "." {
		escaped = "%2E"
	} else if escaped == ".." {
		escaped = "%2E%2E"
	}
	return prefix + "/" + id, prefix + "/" + escaped, nil
}

func (g *Gateway) do(ctx context.Context, spec requestSpec, dest any, requireData bool) error {
	resp, err := g.standardResponse(ctx, spec)
	if err != nil {
		return err
	}
	return decodeSuccess(resp.body, dest, requireData)
}

func (g *Gateway) standardResponse(ctx context.Context, spec requestSpec) (*gatewayResponse, error) {
	resp, err := g.send(ctx, spec)
	if err != nil {
		return nil, err
	}
	if resp.status == 429 {
		if bizErr := rateLimitError(resp.body); bizErr != nil {
			return nil, bizErr
		}
	}
	if resp.status < 200 || resp.status >= 300 {
		return nil, unavailable("gateway returned a non-success HTTP status")
	}
	return resp, nil
}
