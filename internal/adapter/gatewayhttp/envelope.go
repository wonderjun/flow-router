package gatewayhttp

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"strings"

	"flow-router/internal/ports"
)

type envelope struct {
	Code        *int            `json:"code"`
	Message     string          `json:"message"`
	Status      string          `json:"status"`
	TraceID     string          `json:"traceId"`
	Data        json.RawMessage `json:"data"`
	Total       *int64          `json:"total"`
	CurrentPage *int            `json:"currentPage"`
	PageSize    *int            `json:"pageSize"`
	Details     json.RawMessage `json:"details"`
}

type pagination struct {
	Total       int
	CurrentPage int
	PageSize    int
}

func decodeStrict(payload []byte, dest any) error {
	decoder := json.NewDecoder(bytes.NewReader(payload))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(dest); err != nil {
		return err
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		if err == nil {
			return errors.New("multiple JSON values")
		}
		return err
	}
	return nil
}

func decodeEnvelope(payload []byte) (envelope, error) {
	var env envelope
	if err := decodeStrict(payload, &env); err != nil {
		return envelope{}, err
	}
	if env.Code == nil {
		return envelope{}, errMissingEnvelopeCode
	}
	return env, nil
}

var errMissingEnvelopeCode = errors.New("missing envelope code")

func decodeSuccess(payload []byte, dest any, requireData bool) error {
	env, err := decodeEnvelope(payload)
	if err != nil {
		return unavailable("gateway returned a malformed response envelope")
	}
	if *env.Code != 0 {
		return errorFromEnvelope(env)
	}
	if env.Status != "" && env.Status != "success" {
		return unavailable("gateway returned an inconsistent success envelope")
	}
	if requireData {
		if len(env.Data) == 0 || isJSONNull(env.Data) {
			return unavailable("gateway response is missing required data")
		}
		if err := decodeStrict(env.Data, dest); err != nil {
			return unavailable("gateway returned malformed response data")
		}
		return nil
	}
	if len(env.Data) != 0 && !isJSONNull(env.Data) {
		return unavailable("gateway returned unexpected response data")
	}
	return nil
}

func decodePage[T any](payload []byte) ([]T, pagination, error) {
	var zero []T
	env, err := decodeEnvelope(payload)
	if err != nil {
		return zero, pagination{}, unavailable("gateway returned a malformed page envelope")
	}
	if *env.Code != 0 {
		return zero, pagination{}, errorFromEnvelope(env)
	}
	if env.Status != "" && env.Status != "success" {
		return zero, pagination{}, unavailable("gateway returned an inconsistent page envelope")
	}
	if env.Total == nil || env.CurrentPage == nil || env.PageSize == nil {
		return zero, pagination{}, unavailable("gateway page is missing pagination metadata")
	}
	if *env.Total < 0 || *env.CurrentPage < 1 || *env.PageSize < 1 {
		return zero, pagination{}, unavailable("gateway page has invalid pagination metadata")
	}
	maxInt := int64(^uint(0) >> 1)
	if *env.Total > maxInt {
		return zero, pagination{}, unavailable("gateway page total is too large")
	}
	if len(env.Data) == 0 || isJSONNull(env.Data) {
		return zero, pagination{}, unavailable("gateway page is missing its data array")
	}
	var items []T
	if err := decodeStrict(env.Data, &items); err != nil || items == nil {
		return zero, pagination{}, unavailable("gateway page data is not a valid array")
	}
	return items, pagination{
		Total:       int(*env.Total),
		CurrentPage: *env.CurrentPage,
		PageSize:    *env.PageSize,
	}, nil
}

func errorFromEnvelope(env envelope) error {
	message := displayMessage(env.Message, "网关拒绝请求")
	traceID := boundedText(env.TraceID, 128)
	switch *env.Code {
	case 5003, 5004, 5005:
		return ports.NewUnauthenticatedError(*env.Code, message, traceID)
	default:
		return ports.NewBusinessError(*env.Code, message, traceID)
	}
}

func rateLimitError(payload []byte) error {
	if env, err := decodeEnvelope(payload); err == nil && env.Code != nil && *env.Code != 0 {
		return ports.NewBusinessError(*env.Code, displayMessage(env.Message, "请求过于频繁，请稍后重试"), boundedText(env.TraceID, 128))
	}
	if message := errorMessage(payload); message != "" {
		return ports.NewBusinessError(429, displayMessage(message, "请求过于频繁，请稍后重试"), "")
	}
	return nil
}

func errorMessage(payload []byte) string {
	var native struct {
		Message string `json:"message"`
		Error   struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(payload, &native); err != nil {
		return ""
	}
	if strings.TrimSpace(native.Error.Message) != "" {
		return native.Error.Message
	}
	return native.Message
}

func displayMessage(message, fallback string) string {
	if value := boundedText(message, 512); value != "" {
		return value
	}
	return fallback
}

func boundedText(value string, limit int) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return ""
	}
	runes := []rune(value)
	if len(runes) > limit {
		return string(runes[:limit])
	}
	return value
}
