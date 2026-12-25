package ports

import (
	"errors"
	"fmt"
	"strings"
)

// ErrorKind 网关错误的分类。
type ErrorKind int

const (
	// KindBusiness 网关业务拒绝（HTTP 200 + code≠0）：表单校验、凭据错误、
	// 配额不足等，属于「正常失败」，可直接向用户展示。
	KindBusiness ErrorKind = iota
	// KindUnauthenticated 未登录或登录态失效（gateway 5003/5004/5005），
	// 调用方应走刷新/重新登录流程。
	KindUnauthenticated
	// KindUnavailable 网关不可达：网络错误、超时、传输层非 2xx 故障。
	KindUnavailable
)

// String 返回分类的调试名。
func (k ErrorKind) String() string {
	switch k {
	case KindUnauthenticated:
		return "unauthenticated"
	case KindUnavailable:
		return "unavailable"
	default:
		return "business"
	}
}

// Error 是网关业务错误：HTTP 恒 200，以 code≠0 表达失败。
type Error struct {
	// Code 网关业务码；Unavailable 场景为 0。
	Code int
	// Message 网关下发的可展示文案；传输层错误时为中文兜底文案。
	Message string
	// TraceID 网关日志追踪 ID（业务错误时携带）。
	TraceID string
	// Kind 错误分类。
	Kind ErrorKind
	// Reason 仅 KindUnavailable 使用，区分不可达的具体原因（见 UnavailableReason*）。
	Reason string
	// HTTPStatus 仅 UnavailableReasonStatus 使用：网关返回的非 2xx 状态码。
	HTTPStatus int
	// Err 底层原因（如网络错误），仅用于错误链诊断，不参与分类。
	Err error
}

// Unavailable 的具体原因：网络传输失败、网关返回非 2xx、网关响应无法按契约
// 解码。三者对用户都表示「本次没拿到数据」，但提示文案不同。
const (
	UnavailableReasonNetwork  = "network"
	UnavailableReasonStatus   = "status"
	UnavailableReasonProtocol = "protocol"
)

// Error 实现 error 接口，输出人类可读的组合信息。
func (e *Error) Error() string {
	var b strings.Builder
	if e.Message != "" {
		b.WriteString(e.Message)
	}
	if e.Code != 0 {
		fmt.Fprintf(&b, " (code=%d", e.Code)
		if e.TraceID != "" {
			fmt.Fprintf(&b, ", trace=%s", e.TraceID)
		}
		b.WriteString(")")
	} else if e.TraceID != "" {
		fmt.Fprintf(&b, " (trace=%s)", e.TraceID)
	}
	if e.Err != nil && e.Kind == KindUnavailable {
		if b.Len() > 0 {
			b.WriteString(": ")
		}
		b.WriteString(e.Err.Error())
	}
	if b.Len() == 0 {
		b.WriteString("gateway error")
	}
	return b.String()
}

// Unwrap 返回分类哨兵与底层原因，供 errors.Is 判类（如
// errors.Is(err, ports.ErrUnauthenticated)）。
func (e *Error) Unwrap() []error {
	var out []error
	switch e.Kind {
	case KindUnauthenticated:
		out = append(out, ErrUnauthenticated)
	case KindUnavailable:
		out = append(out, ErrUnavailable)
	}
	if e.Err != nil {
		out = append(out, e.Err)
	}
	return out
}

// ErrUnauthenticated 未登录或登录态失效（gateway 5003/5004/5005）。
var ErrUnauthenticated = errors.New("未登录或登录态失效")

// ErrUnavailable 网关不可达。
var ErrUnavailable = errors.New("网关不可达")

// IsUnauthenticated 判断 err 是否为未登录/登录态失效类错误。
func IsUnauthenticated(err error) bool {
	return errors.Is(err, ErrUnauthenticated)
}

// IsUnavailable 判断 err 是否为网关不可达类错误。
func IsUnavailable(err error) bool {
	return errors.Is(err, ErrUnavailable)
}

// NewBusinessError 构造业务拒绝错误（code≠0）。
func NewBusinessError(code int, message, traceID string) *Error {
	return &Error{Code: code, Message: message, TraceID: traceID, Kind: KindBusiness}
}

// NewUnauthenticatedError 构造未登录/登录态失效错误。
func NewUnauthenticatedError(code int, message, traceID string) *Error {
	return &Error{Code: code, Message: message, TraceID: traceID, Kind: KindUnauthenticated}
}

// NewUnavailableError 构造网络传输失败（连接、超时、读写错误）；Message 使用
// 面向用户的兜底文案，cause 作为底层原因保留在错误链上。
func NewUnavailableError(cause error) *Error {
	return &Error{Message: "网络连接失败，请检查网络后重试", Kind: KindUnavailable, Reason: UnavailableReasonNetwork, Err: cause}
}

// NewStatusError 构造「网关返回非 2xx」错误：文案带上状态码，便于用户区分
// 网关故障与本地网络问题。
func NewStatusError(status int) *Error {
	return &Error{
		Message:    fmt.Sprintf("网关返回 HTTP %d，请稍后重试", status),
		Kind:       KindUnavailable,
		Reason:     UnavailableReasonStatus,
		HTTPStatus: status,
	}
}

// NewProtocolError 构造「网关响应无法按契约解码」错误：reason 是适配器给出的
// 英文技术原因（如 gateway returned malformed response data），只用于诊断
// 展示，不作为主文案。
func NewProtocolError(reason string) *Error {
	return &Error{
		Message: "网关响应异常，请稍后重试",
		Kind:    KindUnavailable,
		Reason:  UnavailableReasonProtocol,
		Err:     errors.New(reason),
	}
}

// ErrorDetail 返回可供用户反馈的技术细节：非 2xx 带 status，协议错误带适配器
// 原因，网络错误返回空串（主文案已足够）。
func ErrorDetail(err error) string {
	var e *Error
	if !errors.As(err, &e) || e.Kind != KindUnavailable {
		return ""
	}
	switch e.Reason {
	case UnavailableReasonStatus:
		return fmt.Sprintf("HTTP %d", e.HTTPStatus)
	case UnavailableReasonProtocol:
		if e.Err != nil {
			return e.Err.Error()
		}
	}
	return ""
}

// ErrorMessage 返回适合直接展示的中文文案；nil 返回空串。
// 优先网关下发文案；无文案时按分类给兜底文案；非 ports 错误原样返回。
func ErrorMessage(err error) string {
	if err == nil {
		return ""
	}
	var e *Error
	if errors.As(err, &e) && e.Message != "" {
		return e.Message
	}
	switch {
	case IsUnauthenticated(err):
		return "登录状态已失效，请重新登录"
	case IsUnavailable(err):
		return "网络连接失败，请检查网络后重试"
	case errors.As(err, &e):
		return "操作失败，请稍后重试"
	}
	return err.Error()
}
