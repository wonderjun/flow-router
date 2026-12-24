package updatefeed

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
)

var (
	errInsecureFeedURL  = errors.New("不安全的更新下载地址")
	errTooManyRedirects = errors.New("更新下载重定向次数超限")
)

// manifestFrom 从指定镜像取回完整 manifest 字节（已校验 200 与 1 MiB 上限），
// 不修改 lastServed，避免并发探测中失败/落后的一路覆盖胜出者的记录。
func (s *Source) manifestFrom(ctx context.Context, name string) ([]byte, error) {
	switch name {
	case mirrorGithub:
		rawURL := s.githubBase + "/" + s.githubRepo + "/releases/latest/download/update-" + s.target + ".json"
		return s.getLimited(ctx, rawURL, maxManifestSize)
	case mirrorGitee:
		tag, err := s.resolveGiteeTag(ctx)
		if err != nil {
			return nil, err
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		rawURL := s.giteeBase + "/" + s.giteeRepo + "/releases/download/" + tag + "/update-" + s.target + ".json"
		return s.getLimited(ctx, rawURL, maxManifestSize)
	default:
		return nil, fmt.Errorf("未知镜像: %q", name)
	}
}

// resolveGiteeTag 优先读 6h tag 缓存，未命中再请求 Gitee latest release API（API 读取同样走看门狗与重试）。
func (s *Source) resolveGiteeTag(ctx context.Context) (string, error) {
	s.mu.Lock()
	tag, at := s.giteeTagName, s.giteeTagAt
	s.mu.Unlock()
	if tag != "" && s.now().Before(at.Add(giteeTagTTL)) {
		return tag, nil
	}

	apiURL := s.giteeAPIBase + "/repos/" + s.giteeRepo + "/releases/latest"
	data, err := s.getLimited(ctx, apiURL, maxManifestSize)
	if err != nil {
		return "", err
	}
	var release struct {
		TagName    string `json:"tag_name"`
		Prerelease bool   `json:"prerelease"`
	}
	if err := json.Unmarshal(data, &release); err != nil {
		return "", fmt.Errorf("解析 Gitee release 信息失败: %w", err)
	}
	if release.Prerelease {
		return "", fmt.Errorf("Gitee 最新 release %q 是 prerelease，忽略", release.TagName)
	}
	if release.TagName == "" || strings.TrimSpace(release.TagName) != release.TagName || strings.ContainsAny(release.TagName, "/?#") {
		return "", fmt.Errorf("Gitee 最新 release tag 无效: %q", release.TagName)
	}

	s.mu.Lock()
	s.giteeTagName = release.TagName
	s.giteeTagAt = s.now()
	s.mu.Unlock()
	return release.TagName, nil
}

// getOK 发起 GET（跟随 302），与 MyGo httpGet 对齐：网络错误（外层 ctx 未取消、非安全策略拒绝）
// 与 HTTP 429/500/502/503/504 最多重试 2 次（共 3 次），等待 1s、3s，与 Retry-After 取较大值并封顶
// 30s，等待期间响应 ctx 取消立即返回。返回 200 body 时附带停滞看门狗（每次请求独立 WithCancelCause，
// cancel 由 stallBody.Close 或停滞触发，绝不提前取消）。
func (s *Source) getOK(ctx context.Context, rawURL string) (io.ReadCloser, error) {
	if ctx == nil {
		return nil, errors.New("请求的 context 不能为空")
	}
	if err := checkFeedURL(rawURL); err != nil {
		return nil, err
	}

	var lastErr error
	for attempt := 0; ; attempt++ {
		if err := ctx.Err(); err != nil {
			if lastErr != nil {
				return nil, fmt.Errorf("%w: %w", err, lastErr)
			}
			return nil, err
		}
		reqCtx, cancel := context.WithCancelCause(ctx)
		req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, rawURL, nil)
		if err != nil {
			cancel(context.Canceled)
			return nil, err
		}
		req.Header.Set("User-Agent", userAgent)
		resp, doErr := s.client.Do(req)

		var (
			retryable       bool
			retryAfterValue string
		)
		switch {
		case doErr != nil:
			cancel(context.Canceled)
			if ctx.Err() != nil {
				if lastErr != nil {
					return nil, fmt.Errorf("%w: %w", ctx.Err(), lastErr)
				}
				return nil, ctx.Err()
			}
			if errors.Is(doErr, errInsecureFeedURL) || errors.Is(doErr, errTooManyRedirects) {
				return nil, doErr
			}
			lastErr = &networkError{err: doErr}
			retryable = attempt < len(retryWaits)
		case resp.StatusCode == http.StatusOK:
			return newStallBody(resp.Body, cancel, s.stallTimeout), nil
		default:
			retryAfterValue = resp.Header.Get("Retry-After")
			se := &httpStatusError{url: rawURL, code: resp.StatusCode, stat: resp.Status}
			_ = resp.Body.Close()
			cancel(context.Canceled)
			lastErr = se
			retryable = isTransientStatus(se.code) && attempt < len(retryWaits)
		}

		if !retryable {
			return nil, lastErr
		}
		wait := retryWaitDuration(retryWaits[attempt], retryAfterValue)
		if werr := s.waitRetry(ctx, wait); werr != nil {
			// 同时保留 ctx 取消与最近一次失败原因，便于竞速结局区分「被取消」与「429/网络瞬时失败」。
			return nil, fmt.Errorf("%w: %w", werr, lastErr)
		}
	}
}

// getLimited 读取受大小上限保护的响应体（超出 limit 或读取停滞/出错返回错误，body 总会关闭并停表）。
func (s *Source) getLimited(ctx context.Context, rawURL string, limit int64) ([]byte, error) {
	body, err := s.getOK(ctx, rawURL)
	if err != nil {
		return nil, err
	}
	defer body.Close()
	data, err := io.ReadAll(io.LimitReader(body, limit+1))
	if err != nil {
		return nil, fmt.Errorf("读取响应失败: %w", err)
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("GET %s: 响应体超过 %d 字节上限", rawURL, limit)
	}
	return data, nil
}

// checkFeedURL 只允许 HTTPS，或主机为 loopback（localhost/127.x/::1 等）的 HTTP。
func checkFeedURL(rawURL string) error {
	u, err := url.Parse(rawURL)
	if err != nil {
		return fmt.Errorf("%w: URL 解析失败: %w", errInsecureFeedURL, err)
	}
	if u.Host == "" || u.Hostname() == "" {
		return fmt.Errorf("%w: URL 缺少主机: %q", errInsecureFeedURL, rawURL)
	}
	switch u.Scheme {
	case "https":
		return nil
	case "http":
		if isLoopbackHost(u.Hostname()) {
			return nil
		}
	}
	return fmt.Errorf("%w（仅允许 HTTPS 或 loopback HTTP）: %s", errInsecureFeedURL, rawURL)
}

func isLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// checkFeedRedirect 跟随正常重定向（含 Gitee 302 到 foruda），但限制跳数并拒绝降级到非回环 HTTP。
func checkFeedRedirect(req *http.Request, via []*http.Request) error {
	if len(via) >= maxRedirects {
		return fmt.Errorf("%w（超过 %d 次）", errTooManyRedirects, maxRedirects)
	}
	return checkFeedURL(req.URL.String())
}
