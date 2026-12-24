package gatewayhttp

import (
	"context"
	"strings"
	"time"

	"flow-router/internal/domain/apikey"
)

const (
	apiKeyPageSize = 100
	maxAPIKeys     = 10000
)

type apiKeyItemDTO struct {
	KeyID            string     `json:"keyId"`
	Name             string     `json:"name"`
	Description      string     `json:"description"`
	KeyPrefix        string     `json:"keyPrefix"`
	CreditLimit      *string    `json:"creditLimit"`
	CreditUsed       string     `json:"creditUsed"`
	ExpireAt         time.Time  `json:"expireAt"`
	Status           string     `json:"status"`
	LastUsedAt       *time.Time `json:"lastUsedAt"`
	CreatedAt        time.Time  `json:"createdAt"`
	PlatformGroupIDs []string   `json:"platformGroupIds"`
}

type apiKeyCreateDTO struct {
	apiKeyItemDTO
	APIKey string `json:"apiKey"`
}

type apiKeyCreateRequest struct {
	Name             string   `json:"name"`
	Description      string   `json:"description"`
	CreditLimit      *string  `json:"creditLimit,omitempty"`
	ExpireAt         *string  `json:"expireAt,omitempty"`
	PlatformGroupIDs []string `json:"platformGroupIds"`
}

type apiKeyUpdateRequest struct {
	Name             *string   `json:"name,omitempty"`
	Description      *string   `json:"description,omitempty"`
	CreditLimit      *string   `json:"creditLimit,omitempty"`
	ExpireAt         *string   `json:"expireAt,omitempty"`
	PlatformGroupIDs *[]string `json:"platformGroupIds,omitempty"`
}

func (g *Gateway) List(ctx context.Context) ([]apikey.Key, error) {
	if ctx == nil {
		return nil, unavailable("gateway request context is nil")
	}
	keys := make([]apikey.Key, 0)
	seen := make(map[string]struct{})
	total := -1
	for pageNumber := 1; ; pageNumber++ {
		if pageNumber > maxAPIKeys/apiKeyPageSize {
			return nil, unavailable("gateway API key pagination exceeded its page limit")
		}
		resp, err := g.standardResponse(ctx, requestSpec{
			method: "GET",
			path:   "/api/v1/apikey/list",
			query: intQuery(map[string]int{
				"currentPage": pageNumber,
				"pageSize":    apiKeyPageSize,
			}),
			authenticated: true,
		})
		if err != nil {
			return nil, err
		}
		items, page, err := decodePage[apiKeyItemDTO](resp.body)
		if err != nil {
			return nil, err
		}
		if page.Total > maxAPIKeys || page.CurrentPage != pageNumber || page.PageSize != apiKeyPageSize {
			return nil, unavailable("gateway API key page metadata is inconsistent")
		}
		if total == -1 {
			total = page.Total
		} else if page.Total != total {
			return nil, unavailable("gateway API key total changed during pagination")
		}
		expected := apiKeyPageSize
		if remaining := total - (pageNumber-1)*apiKeyPageSize; remaining < expected {
			expected = remaining
		}
		if expected < 0 || len(items) != expected || len(keys)+len(items) > total {
			return nil, unavailable("gateway API key page item count is inconsistent")
		}
		for _, item := range items {
			key, err := mapAPIKey(item)
			if err != nil {
				return nil, err
			}
			if _, exists := seen[key.KeyID]; exists {
				return nil, unavailable("gateway API key pagination returned a duplicate key")
			}
			seen[key.KeyID] = struct{}{}
			keys = append(keys, key)
		}
		if len(keys) == total {
			return keys, nil
		}
	}
}

func (g *Gateway) Create(ctx context.Context, in apikey.CreateInput) (apikey.Key, string, error) {
	var data apiKeyCreateDTO
	err := g.do(ctx, requestSpec{
		method: "POST",
		path:   "/api/v1/apikey/create",
		body: apiKeyCreateRequest{
			Name:             in.Name,
			Description:      in.Description,
			CreditLimit:      in.CreditLimit,
			ExpireAt:         in.ExpireAt,
			PlatformGroupIDs: in.PlatformGroupIDs,
		},
		authenticated: true,
	}, &data, true)
	if err != nil {
		return apikey.Key{}, "", err
	}
	key, err := mapAPIKey(data.apiKeyItemDTO)
	if err != nil {
		return apikey.Key{}, "", err
	}
	if strings.TrimSpace(data.APIKey) == "" {
		return apikey.Key{}, "", unavailable("gateway create response is missing the one-time API key")
	}
	return key, data.APIKey, nil
}

func (g *Gateway) Update(ctx context.Context, keyID string, in apikey.UpdateInput) error {
	path, rawPath, err := endpoint("/api/v1/apikey/update", keyID)
	if err != nil {
		return unavailable("invalid gateway resource id")
	}
	return g.do(ctx, requestSpec{
		method:  "PUT",
		path:    path,
		rawPath: rawPath,
		body: apiKeyUpdateRequest{
			Name:             in.Name,
			Description:      in.Description,
			CreditLimit:      in.CreditLimit,
			ExpireAt:         in.ExpireAt,
			PlatformGroupIDs: in.PlatformGroupIDs,
		},
		authenticated: true,
	}, nil, false)
}

func (g *Gateway) Revoke(ctx context.Context, keyID string) error {
	path, rawPath, err := endpoint("/api/v1/apikey/revoke", keyID)
	if err != nil {
		return unavailable("invalid gateway resource id")
	}
	return g.do(ctx, requestSpec{
		method:        "POST",
		path:          path,
		rawPath:       rawPath,
		authenticated: true,
	}, nil, false)
}

func (g *Gateway) Delete(ctx context.Context, keyID string) error {
	path, rawPath, err := endpoint("/api/v1/apikey", keyID)
	if err != nil {
		return unavailable("invalid gateway resource id")
	}
	return g.do(ctx, requestSpec{
		method:        "DELETE",
		path:          path,
		rawPath:       rawPath,
		authenticated: true,
	}, nil, false)
}

func mapAPIKey(item apiKeyItemDTO) (apikey.Key, error) {
	if strings.TrimSpace(item.KeyID) == "" || strings.TrimSpace(item.Name) == "" || strings.TrimSpace(item.KeyPrefix) == "" ||
		strings.TrimSpace(item.Status) == "" || item.ExpireAt.IsZero() || item.CreatedAt.IsZero() || item.PlatformGroupIDs == nil {
		return apikey.Key{}, unavailable("gateway returned an incomplete API key")
	}
	return apikey.Key{
		KeyID:            item.KeyID,
		Name:             item.Name,
		Description:      item.Description,
		KeyPrefix:        item.KeyPrefix,
		CreditLimit:      item.CreditLimit,
		CreditUsed:       item.CreditUsed,
		ExpireAt:         item.ExpireAt,
		Status:           item.Status,
		LastUsedAt:       item.LastUsedAt,
		CreatedAt:        item.CreatedAt,
		PlatformGroupIDs: item.PlatformGroupIDs,
	}, nil
}
