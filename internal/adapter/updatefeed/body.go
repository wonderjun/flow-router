package updatefeed

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// ErrStalled 表示响应头到达后 body 在 StallTimeout 内没有任何字节到达而被主动取消。
// 属于网络类失败：Manifest 视为该镜像失败并回退或判负，Open 切换到下一候选下载地址。
var ErrStalled = errors.New("更新下载连接停滞")

const (
	defaultStallTimeout = 60 * time.Second
	maxRetryWait        = 30 * time.Second
)

// retryWaits 与 MyGo httpRetries 对齐：首次失败后等 1s、第二次失败后等 3s，共尝试 3 次。
var retryWaits = []time.Duration{time.Second, 3 * time.Second}

// networkError 标记请求建立阶段的网络类错误，供重试与竞速结局分类识别。
type networkError struct{ err error }

func (e *networkError) Error() string { return e.err.Error() }
func (e *networkError) Unwrap() error { return e.err }

// httpStatusError 携带非 200 响应状态码，区分瞬时状态（429/5xx）与确定性 HTTP 响应（如 404）。
type httpStatusError struct {
	url  string
	code int
	stat string
}

func (e *httpStatusError) Error() string { return fmt.Sprintf("GET %s: %s", e.url, e.stat) }

func isTransientStatus(code int) bool {
	switch code {
	case http.StatusTooManyRequests, http.StatusInternalServerError, http.StatusBadGateway,
		http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return true
	}
	return false
}

// retryWaitDuration 取重试基准等待与 Retry-After（秒）的较大值，封顶 30s。
func retryWaitDuration(base time.Duration, retryAfterHeader string) time.Duration {
	wait := base
	s := strings.TrimSpace(retryAfterHeader)
	n, err := strconv.ParseUint(s, 10, 64)
	switch {
	case err == nil && n > 0:
		if n >= 30 { // 直接封顶，避免超大秒数乘 time.Second 溢出
			return maxRetryWait
		}
		if d := time.Duration(n) * time.Second; d > wait {
			wait = d
		}
	case errors.Is(err, strconv.ErrRange) && s != "" && strings.Trim(s, "0123456789") == "":
		// 超过 uint64 的纯数字正秒数视为极大 Retry-After，封顶 30s。
		return maxRetryWait
	}
	return min(wait, maxRetryWait)
}

func waitRetryContext(ctx context.Context, d time.Duration) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if d <= 0 {
		return nil
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// stallBody 参考 MyGo stalledBody：Read 只在收到字节时刷新 last（原子时间戳），
// time.AfterFunc 回调按 d/4 周期检查是否超过 d 无新字节，避免每字节 Reset 定时器。
// 超时触发 cancel(ErrStalled) 让底层 Read 报错；Close 停表并 cancel，两者用 atomic 与
// mu 协作保证只关闭一次、Close 后不再重新武装 timer。
type stallBody struct {
	body   io.ReadCloser
	cancel context.CancelCauseFunc
	d      time.Duration

	last    atomic.Int64 // 最近一次读到字节的 UnixNano
	stalled atomic.Bool  // 看门狗已因停滞触发 cancel
	closed  atomic.Bool  // Close 已执行清理

	mu    sync.Mutex // 保护 timer 的 Reset/Stop/nil，防止 Close 后回调再次武装
	timer *time.Timer
}

func newStallBody(body io.ReadCloser, cancel context.CancelCauseFunc, d time.Duration) *stallBody {
	if d <= 0 {
		d = defaultStallTimeout
	}
	b := &stallBody{body: body, cancel: cancel, d: d}
	b.last.Store(time.Now().UnixNano())
	// 先用极长时长创建并 Stop，在 mu 内发布 timer 指针后再 Reset 到正常间隔，
	// 保证回调不可能在 b.timer 赋值完成前运行（与 MyGo 注释同理并加 mu 保护）。
	b.mu.Lock()
	b.timer = time.AfterFunc(1<<63-1, b.check)
	b.timer.Stop()
	b.timer.Reset(b.interval())
	b.mu.Unlock()
	return b
}

func (b *stallBody) interval() time.Duration {
	iv := b.d / 4
	if iv < time.Millisecond {
		return time.Millisecond
	}
	return iv
}

func (b *stallBody) check() {
	if b.closed.Load() || b.stalled.Load() {
		return
	}
	if time.Since(time.Unix(0, b.last.Load())) >= b.d {
		if b.stalled.CompareAndSwap(false, true) {
			b.cancel(ErrStalled)
		}
		return
	}
	b.mu.Lock()
	if !b.closed.Load() && b.timer != nil {
		b.timer.Reset(b.interval())
	}
	b.mu.Unlock()
}

func (b *stallBody) Read(p []byte) (int, error) {
	n, err := b.body.Read(p)
	if n > 0 {
		b.last.Store(time.Now().UnixNano())
	}
	if err != nil && b.stalled.Load() && !errors.Is(err, ErrStalled) {
		return n, fmt.Errorf("%w: %v", ErrStalled, err)
	}
	return n, err
}

func (b *stallBody) Close() error {
	if !b.closed.CompareAndSwap(false, true) {
		return nil
	}
	b.mu.Lock()
	if b.timer != nil {
		b.timer.Stop()
		b.timer = nil
	}
	b.mu.Unlock()
	b.cancel(context.Canceled)
	return b.body.Close()
}

// failoverBody 顺序读取候选地址的流；当前候选在 body 中途停滞或网络失败且外层 ctx
// 未取消时关闭当前流并切换下一候选，同时在新流上跳过已向调用方交付的字节偏移，
// 使调用方读到的仍是连续完整字节流（真实双镜像为同一制品，字节一致）。正常 EOF 不换源。
// 供单个 goroutine 顺序 Read/Close（与 MyGo Install 的用法一致），内层 stallBody 并发安全。
type failoverBody struct {
	s    *Source
	ctx  context.Context
	urls []string

	next       int           // urls 中下一个待尝试下标
	cur        io.ReadCloser // 当前活动流（内部流位置已对齐 delivered）
	delivered  int64         // 已向调用方交付的总字节数
	pendingErr error         // 已交付 n 字节时暂存给下一次 Read 的错误
	lastErr    error         // 最近一次候选失败原因（候选耗尽时返回）
	closed     bool
}

func newFailoverBody(ctx context.Context, s *Source, urls []string) (*failoverBody, error) {
	b := &failoverBody{s: s, ctx: ctx, urls: urls}
	if err := b.openNext(); err != nil {
		return nil, err
	}
	return b, nil
}

// openNext 从 urls[next:] 逐个尝试直到打开可用流并对齐 delivered 偏移；全部失败返回最后错误。
func (b *failoverBody) openNext() error {
	for b.next < len(b.urls) {
		if b.ctx.Err() != nil {
			return b.ctx.Err()
		}
		rawURL := b.urls[b.next]
		b.next++
		body, err := b.s.getOK(b.ctx, rawURL)
		if err != nil {
			b.lastErr = err
			continue
		}
		if b.delivered > 0 {
			if _, err := io.CopyN(io.Discard, body, b.delivered); err != nil {
				_ = body.Close()
				if errors.Is(err, io.EOF) {
					// 候选流比已交付字节还短：必须报错而不是把 EOF 当成正常结束，
					// 否则调用方会把截断的文件误认为完整文件。
					err = fmt.Errorf("候选下载流不足已交付的 %d 字节: %w", b.delivered, io.ErrUnexpectedEOF)
				}
				b.lastErr = err
				continue
			}
		}
		b.cur = body
		return nil
	}
	if b.lastErr != nil {
		return b.lastErr
	}
	return errors.New("没有可用的下载地址")
}

func (b *failoverBody) closeCurrent() {
	if b.cur != nil {
		_ = b.cur.Close()
		b.cur = nil
	}
}

func (b *failoverBody) Read(p []byte) (int, error) {
	if b.closed {
		return 0, io.ErrClosedPipe
	}
	if len(p) == 0 {
		return 0, nil
	}
	if b.pendingErr != nil {
		err := b.pendingErr
		b.pendingErr = nil
		return 0, err
	}
	for {
		if b.cur == nil {
			if err := b.openNext(); err != nil {
				// 调用方已取消时优先返回取消错误，而不是某个候选残留的网络错误。
				if cerr := b.ctx.Err(); cerr != nil {
					return 0, cerr
				}
				if b.lastErr != nil {
					return 0, b.lastErr
				}
				return 0, err
			}
		}
		n, err := b.cur.Read(p)
		if n > 0 {
			b.delivered += int64(n)
			if err != nil {
				b.closeCurrent()
				if errors.Is(err, io.EOF) {
					b.pendingErr = io.EOF
				} else if switchErr := b.openNext(); switchErr != nil {
					b.pendingErr = err
				}
			}
			return n, nil
		}
		if err == nil {
			return 0, nil
		}
		if errors.Is(err, io.EOF) {
			b.closeCurrent()
			return 0, io.EOF
		}
		b.lastErr = err
		b.closeCurrent()
		if b.ctx.Err() != nil {
			return 0, err
		}
		if switchErr := b.openNext(); switchErr != nil {
			return 0, b.lastErr
		}
	}
}

func (b *failoverBody) Close() error {
	if b.closed {
		return nil
	}
	b.closed = true
	b.closeCurrent()
	return nil
}
