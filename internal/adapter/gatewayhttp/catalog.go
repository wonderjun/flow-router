package gatewayhttp

import (
	"context"
	"strings"

	"flow-router/internal/domain/catalog"
	"flow-router/internal/ports"
)

func (g *Gateway) Models(ctx context.Context) ([]catalog.Model, error) {
	resp, err := g.send(ctx, requestSpec{
		method:        "GET",
		path:          "/v1/models",
		authenticated: true,
	})
	if err != nil {
		return nil, err
	}
	if resp.status == 401 {
		message := displayMessage(errorMessage(resp.body), "登录状态已失效，请重新登录")
		return nil, ports.NewUnauthenticatedError(401, message, "")
	}
	if resp.status == 429 {
		if bizErr := rateLimitError(resp.body); bizErr != nil {
			return nil, bizErr
		}
	}
	if resp.status < 200 || resp.status >= 300 {
		return nil, unavailable("gateway returned a non-success HTTP status")
	}
	var models []catalog.Model
	if err := decodeSuccess(resp.body, &models, true); err != nil {
		return nil, err
	}
	if models == nil {
		return nil, unavailable("gateway models data is not an array")
	}
	for _, model := range models {
		if strings.TrimSpace(model.ModelKey) == "" || strings.TrimSpace(model.ModelName) == "" {
			return nil, unavailable("gateway returned an incomplete model")
		}
		for _, protocol := range model.Protocols {
			if strings.TrimSpace(protocol.ProtocolType) == "" || strings.TrimSpace(protocol.ApiFormat) == "" {
				return nil, unavailable("gateway returned an incomplete model protocol")
			}
		}
		for _, group := range model.Groups {
			if strings.TrimSpace(group.PlatformGroupID) == "" || strings.TrimSpace(group.GroupCode) == "" || strings.TrimSpace(group.BillingMode) == "" {
				return nil, unavailable("gateway returned an incomplete model group")
			}
		}
	}
	return models, nil
}
