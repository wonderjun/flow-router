// Package updatefeed 是 ports.UpdateSource 与 ports.Updater 的双镜像实现：
// 在 Gitee（国内）与 GitHub（国际）Release 之间选择 manifest 与资产下载来源，
// 只做传输与来源偏好持久化；签名校验、安装与重启仍由 MyGo Updater 完成。
//
// 线程模型：Manifest/Open/LoadPrefs/SavePrefs 会阻塞做网络或磁盘 IO，只能在
// MyGo 或 app 的后台 goroutine 调用；Mirror/SetMirror/LastServed 只读写互斥锁
// 保护的内存状态（SetMirror 本身不落盘），供主线程控件回调调用，绝不持锁等待 IO。
package updatefeed

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/netproxy"

	"flow-router/internal/ports"
)

const (
	mirrorGitee  = "gitee"
	mirrorGithub = "github"

	// giteeTagTTL 是 Gitee 最新 tag 缓存有效期，避免每次检查都消耗匿名 API 限额。
	giteeTagTTL = 6 * time.Hour
	// probeWinnerTTL 是另一路「成功/拿到确定性 HTTP 响应」时探测胜出者的缓存有效期（7 天）。
	probeWinnerTTL = 7 * 24 * time.Hour
	// probeTransientTTL 是另一路「瞬时失败（网络错/停滞/429/5xx）」时胜出者的缓存有效期（1h）。
	probeTransientTTL = time.Hour
	// probeLoserGrace 是竞速选出首胜者后给另一路完成在途结果以判定结局的宽限时间。
	probeLoserGrace = 80 * time.Millisecond
	// probeCancelWait 是取消另一路后等待其退出并上报结局的上限（防止异常传输实现拖住返回）。
	probeCancelWait = 200 * time.Millisecond
	// maxManifestSize 与 MyGo internal/update.MaxManifestSize（1 MiB）保持一致。
	maxManifestSize = 1 << 20

	responseHeaderTimeout = 30 * time.Second
	maxRedirects          = 10
	userAgent             = "flow-router-updater"
	debugEnv              = "FLOW_ROUTER_UPDATE_FEED_DEBUG"

	defaultGithubBase   = "https://github.com"
	defaultGiteeBase    = "https://gitee.com"
	defaultGiteeAPIBase = "https://gitee.com/api/v5"
)

// Options 配置更新下载源；测试通过 Base、Client 与 Now 注入本地服务，不触达真实站点。
type Options struct {
	Github       string                 // "owner/repo"，须与 mygo.json 的 updates.github 一致
	Gitee        string                 // "owner/repo"
	Target       string                 // manifest 目标名，如 "darwin-arm64"；空则 runtime.GOOS+"-"+runtime.GOARCH
	UserDataDir  func() (string, error) // 偏好文件所在目录；nil 则不持久化
	Client       *http.Client           // 空则 netproxy.Transport().Clone() + ResponseHeaderTimeout 30s
	Now          func() time.Time       // 测试注入
	GithubBase   string                 // 测试覆盖，默认 "https://github.com"
	GiteeBase    string                 // 测试覆盖，默认 "https://gitee.com"
	GiteeAPIBase string                 // 测试覆盖，默认 "https://gitee.com/api/v5"
	StallTimeout time.Duration          // body 无任何字节到达的停滞超时；≤0 默认 60s
}

// Source 实现 ports.UpdateSource，并按镜像偏好路由 manifest 与资产请求。
// 不可变配置在构造后只读；可变状态全部由 mu 保护，文件读写另由 prefsMu 串行化。
type Source struct {
	githubRepo   string
	giteeRepo    string
	target       string
	userDataDir  func() (string, error)
	client       *http.Client
	now          func() time.Time
	stallTimeout time.Duration
	// waitRetry 在重试等待期间阻塞并响应 ctx 取消；默认 waitRetryContext，测试可替换为快速实现。
	// 仅在构造后、暴露给并发调用方之前替换（或测试单线程准备阶段），运行期只读。
	waitRetry    func(ctx context.Context, d time.Duration) error
	githubBase   string
	giteeBase    string
	giteeAPIBase string

	prefsMu sync.Mutex

	mu           sync.Mutex
	mirror       ports.UpdateMirror
	giteeTagName string
	giteeTagAt   time.Time
	probedMirror string
	probedAt     time.Time
	probedTTL    time.Duration
	lastServed   string
}

// 编译期契约。
var (
	_ ports.UpdateSource = (*Source)(nil)
	_ mygo.UpdateSource  = (*Source)(nil)
)

// NewSource 校验仓库坐标与目标名并构造更新源；构造本身不访问网络。
func NewSource(opts Options) (*Source, error) {
	if err := validateRepo("Github", opts.Github); err != nil {
		return nil, err
	}
	if err := validateRepo("Gitee", opts.Gitee); err != nil {
		return nil, err
	}
	target := opts.Target
	if target == "" {
		target = runtime.GOOS + "-" + runtime.GOARCH
	}
	if strings.TrimSpace(target) == "" || strings.TrimSpace(target) != target || strings.ContainsAny(target, "/?#") {
		return nil, fmt.Errorf("Target 必须是非空目标名: %q", target)
	}

	githubBase := strings.TrimRight(orDefault(opts.GithubBase, defaultGithubBase), "/")
	giteeBase := strings.TrimRight(orDefault(opts.GiteeBase, defaultGiteeBase), "/")
	giteeAPIBase := strings.TrimRight(orDefault(opts.GiteeAPIBase, defaultGiteeAPIBase), "/")
	// 本地端到端测试钩子：仅接受回环 http URL，其他值一律忽略。
	if raw := strings.TrimSpace(os.Getenv(debugEnv)); raw != "" {
		if u, err := url.Parse(raw); err == nil && u.Scheme == "http" && u.Host != "" && u.User == nil && isLoopbackHost(u.Hostname()) {
			githubBase = strings.TrimRight(u.String(), "/")
		}
	}

	client := opts.Client
	if client == nil {
		transport := netproxy.Transport().Clone()
		transport.ResponseHeaderTimeout = responseHeaderTimeout
		client = &http.Client{Transport: transport}
	} else {
		// 浅拷贝调用方 Client，避免改写其字段造成竞态；同时补上重定向安全策略。
		clone := *client
		client = &clone
	}
	client.CheckRedirect = checkFeedRedirect

	stallTimeout := opts.StallTimeout
	if stallTimeout <= 0 {
		stallTimeout = defaultStallTimeout
	}
	s := &Source{
		githubRepo:   opts.Github,
		giteeRepo:    opts.Gitee,
		target:       target,
		userDataDir:  opts.UserDataDir,
		client:       client,
		now:          opts.Now,
		stallTimeout: stallTimeout,
		waitRetry:    waitRetryContext,
		githubBase:   githubBase,
		giteeBase:    giteeBase,
		giteeAPIBase: giteeAPIBase,
	}
	if s.now == nil {
		s.now = time.Now
	}
	s.mirror = ports.MirrorAuto
	return s, nil
}

func validateRepo(field, repo string) error {
	if strings.Count(repo, "/") != 1 || strings.ContainsAny(repo, " \t\r\n?#") {
		return fmt.Errorf("%s 必须是 owner/repo 形式: %q", field, repo)
	}
	owner, name, _ := strings.Cut(repo, "/")
	if owner == "" || name == "" {
		return fmt.Errorf("%s 的 owner 与 repo 均不能为空: %q", field, repo)
	}
	return nil
}

func orDefault(value, fallback string) string {
	if value == "" {
		return fallback
	}
	return value
}

func normalizeMirror(m ports.UpdateMirror) ports.UpdateMirror {
	switch m {
	case ports.MirrorGitee:
		return ports.MirrorGitee
	case ports.MirrorGithub:
		return ports.MirrorGithub
	default:
		return ports.MirrorAuto
	}
}

// SetMirror 只更新内存中的下载源偏好，立即对后续 Manifest 调用生效；
// 主线程或后台 goroutine 均可调用（不读盘、不落盘，持久化由 SavePrefs 负责）。
func (s *Source) SetMirror(m ports.UpdateMirror) {
	s.mu.Lock()
	s.mirror = normalizeMirror(m)
	s.mu.Unlock()
}

// Mirror 返回当前下载源偏好；主线程或后台 goroutine 均可调用。
func (s *Source) Mirror() ports.UpdateMirror {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.mirror
}

// LastServed 返回最近一次成功提供 manifest 的镜像（"gitee"/"github"/""）；
// 主线程或后台 goroutine 均可调用。
func (s *Source) LastServed() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lastServed
}

func (s *Source) setLastServed(mirror string) {
	s.mu.Lock()
	s.lastServed = mirror
	s.mu.Unlock()
}

// Manifest 按镜像偏好返回更新 manifest；只在后台 goroutine 调用（网络 IO），
// 返回的 body 由调用方 Close。prereleases 保留接口契约：两条源当前均只取正式版
// 通道（GitHub latest/download 与 Gitee 非 prerelease 最新 release），prerelease
// 版本的 Gitee release 一律视为不可用。manifest body 全程受停滞看门狗保护，
// 读取中途停滞视为该镜像失败（顺序模式回退另一镜像，竞速模式判该路失败）。
func (s *Source) Manifest(ctx context.Context, prereleases bool) (io.ReadCloser, error) {
	if ctx == nil {
		return nil, errors.New("Manifest 的 context 不能为空")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	var (
		order            []string
		usedCachedWinner bool
	)
	switch s.Mirror() {
	case ports.MirrorGitee:
		order = []string{mirrorGitee, mirrorGithub}
	case ports.MirrorGithub:
		order = []string{mirrorGithub, mirrorGitee}
	default:
		if winner := s.cachedProbeWinner(); winner != "" {
			usedCachedWinner = true
			other := mirrorGitee
			if winner == mirrorGitee {
				other = mirrorGithub
			}
			order = []string{winner, other}
		} else {
			return s.raceManifest(ctx)
		}
	}

	var errs []error
	for i, name := range order {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		data, err := s.manifestFrom(ctx, name)
		if err == nil {
			if usedCachedWinner && i > 0 {
				// 缓存的胜出者失败、靠另一镜像兜底成功：清除胜出者缓存，下次重新竞速。
				s.clearProbeWinner()
			}
			s.setLastServed(name)
			return io.NopCloser(bytes.NewReader(data)), nil
		}
		errs = append(errs, fmt.Errorf("%s: %w", name, err))
	}
	return nil, fmt.Errorf("获取更新 manifest 失败: %w", errors.Join(errs...))
}

// Open 下载 manifest 指定的更新文件；只在后台 goroutine 调用（网络 IO），
// 返回的 body 由调用方 Close。上次 manifest 来自 Gitee 时优先把本仓库的 GitHub
// 资产地址改写到 Gitee：先对改写地址做完整重试，失败再回退原地址（同样带重试）；
// 返回流读取途中若某候选停滞/网络失败，failoverBody 还会切换到下一候选对齐偏移续传。
func (s *Source) Open(ctx context.Context, rawURL string) (io.ReadCloser, error) {
	if ctx == nil {
		return nil, errors.New("Open 的 context 不能为空")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var urls []string
	if s.LastServed() == mirrorGitee {
		ghPrefix := s.githubBase + "/" + s.githubRepo + "/releases/download/"
		if strings.HasPrefix(rawURL, ghPrefix) {
			giteeURL := s.giteeBase + "/" + s.giteeRepo + "/releases/download/" + strings.TrimPrefix(rawURL, ghPrefix)
			urls = append(urls, giteeURL)
		}
	}
	urls = append(urls, rawURL)
	body, err := newFailoverBody(ctx, s, urls)
	if err != nil {
		return nil, err
	}
	return body, nil
}

type manifestResult struct {
	mirror string
	data   []byte
	err    error
}

type attemptOutcome int

const (
	outcomeCanceled     attemptOutcome = iota // 被取消：无任何 HTTP 状态、网络错或停滞结局
	outcomeSuccess                            // 成功拿到完整 manifest（输了竞速但已完成）
	outcomeHTTPResponse                       // 拿到确定性 HTTP 响应（非瞬时 4xx 或 200 内容不符）
	outcomeTransient                          // 瞬时失败：网络错误、ErrStalled 或 429/5xx
)

// raceManifest 并发请求两个镜像，返回首个成功者并取消另一路 ctx；
// 两路都失败才报错。胜出者是否写入缓存及缓存 TTL 取决于另一路结局：
// 成功/确定性 HTTP 响应记 7 天；瞬时失败只记 1 小时；被取消不记录（仅本次使用胜出者）。
func (s *Source) raceManifest(ctx context.Context) (io.ReadCloser, error) {
	raceCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	ch := make(chan manifestResult, 2)
	for _, name := range []string{mirrorGithub, mirrorGitee} {
		go func(name string) {
			data, err := s.manifestFrom(raceCtx, name)
			ch <- manifestResult{mirror: name, data: data, err: err}
		}(name)
	}

	var got []manifestResult
	winnerIdx := -1
	for len(got) < 2 {
		res := <-ch
		got = append(got, res)
		if res.err == nil {
			winnerIdx = len(got) - 1
			break
		}
	}
	if winnerIdx == -1 {
		cancel()
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		var errs []error
		for _, r := range got {
			errs = append(errs, fmt.Errorf("%s: %w", r.mirror, r.err))
		}
		return nil, fmt.Errorf("并发探测更新源均失败: %w", errors.Join(errs...))
	}
	winRes := got[winnerIdx]

	// 先收集另一路结局：已在结果集中则直接采用；否则给短宽限让其完成，再取消并短等其退出。
	var (
		loser      manifestResult
		loserKnown bool
	)
	for i, r := range got {
		if i != winnerIdx {
			loser, loserKnown = r, true
		}
	}
	if !loserKnown {
		timer := time.NewTimer(probeLoserGrace)
		select {
		case loser = <-ch:
			loserKnown = true
			timer.Stop()
		case <-timer.C:
		}
	}
	cancel()
	if !loserKnown {
		timer := time.NewTimer(probeCancelWait)
		select {
		case loser = <-ch:
			loserKnown = true
			timer.Stop()
		case <-timer.C:
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	outcome := outcomeCanceled
	if loserKnown {
		outcome = classifyAttemptError(loser.err)
	}
	s.recordProbeOutcome(winRes.mirror, outcome)
	return io.NopCloser(bytes.NewReader(winRes.data)), nil
}

func classifyAttemptError(err error) attemptOutcome {
	switch {
	case err == nil:
		return outcomeSuccess
	case errors.Is(err, ErrStalled):
		return outcomeTransient
	}
	var se *httpStatusError
	if errors.As(err, &se) {
		if isTransientStatus(se.code) || se.code >= 500 && se.code < 600 {
			return outcomeTransient
		}
		return outcomeHTTPResponse
	}
	var ne *networkError
	if errors.As(err, &ne) {
		return outcomeTransient
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return outcomeCanceled
	}
	return outcomeHTTPResponse
}

func (s *Source) recordProbeOutcome(winner string, outcome attemptOutcome) {
	now := s.now()
	var ttl time.Duration
	switch outcome {
	case outcomeSuccess, outcomeHTTPResponse:
		ttl = probeWinnerTTL
	case outcomeTransient:
		ttl = probeTransientTTL
	}

	s.mu.Lock()
	if ttl == 0 {
		s.probedMirror = ""
		s.probedAt = time.Time{}
		s.probedTTL = 0
	} else {
		s.probedMirror = winner
		s.probedAt = now
		s.probedTTL = ttl
	}
	s.lastServed = winner
	s.mu.Unlock()

	if err := s.SavePrefs(context.Background()); err != nil {
		log.Printf("保存更新源探测结果失败: %v", err)
	}
}

func (s *Source) clearProbeWinner() {
	s.mu.Lock()
	s.probedMirror = ""
	s.probedAt = time.Time{}
	s.probedTTL = 0
	s.mu.Unlock()
	if err := s.SavePrefs(context.Background()); err != nil {
		log.Printf("清除更新源探测缓存失败: %v", err)
	}
}

func (s *Source) cachedProbeWinner() string {
	now := s.now()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.probedMirror != mirrorGitee && s.probedMirror != mirrorGithub || s.probedAt.IsZero() {
		return ""
	}
	ttl := s.probedTTL
	if ttl <= 0 {
		ttl = probeWinnerTTL
	}
	if !now.Before(s.probedAt.Add(ttl)) {
		return ""
	}
	return s.probedMirror
}
