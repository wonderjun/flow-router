package app

import (
	"context"
	"time"
)

// Status 异步加载状态。
type Status int

const (
	// StatusIdle 尚未发起加载。
	StatusIdle Status = iota
	// StatusLoading 加载中（保留上一次的数据展示）。
	StatusLoading
	// StatusReady 加载成功。
	StatusReady
	// StatusError 加载失败（err 为可展示错误）。
	StatusError
)

// Loaded 页面异步加载状态（泛型数据槽）。零值即 StatusIdle。
//
// 所有写入都发生在主线程（Load 在主线程置 loading、结果经 dispatcher
// 发布回主线程）；fetch 的执行体在后台 goroutine 里只调用 ports。
type Loaded[T any] struct {
	status  Status
	data    T
	err     error
	gen     uint64 // 世代号：发起序号，过期结果据此丢弃
	settled bool   // 是否已收到过成功结果（失败/重试中可保留上次成功数据）
}

// Status 返回当前加载状态。
func (l *Loaded[T]) Status() Status { return l.status }

// Data 返回数据（无论状态；加载中可保留旧数据继续展示）。
func (l *Loaded[T]) Data() T { return l.data }

// Err 返回加载失败的可展示错误。
func (l *Loaded[T]) Err() error { return l.err }

// HasData 报告是否已有成功数据；首次加载或首次失败为 false，成功后重试为 true。
func (l *Loaded[T]) HasData() bool {
	return l.settled || l.status == StatusReady
}

// resetPage 实现 app.pageResetter：登出/会话失效时整体清零。
func (l *Loaded[T]) resetPage() {
	*l = Loaded[T]{}
}

// loadResult Load 的发布载荷；epoch 与 gen 同时过滤，reset 后 gen 碰撞也
// 不能把旧会话结果写入新账号页面。
type loadResult[T any] struct {
	epoch uint64
	gen   uint64
	data  T
	err   error
}

// Load 发起一次异步加载（Go 方法不能带类型参数，故为包级函数）：
//
//   - 主线程同步置 loading（保留旧数据）并推进世代号，绑定会话身份；
//   - fetch 经 a.callBound 在后台执行（认证注入、单飞刷新、Save、重试）；
//   - dispatcher 回调执行时同时检查 epoch 与 gen，过期/已登出一律丢弃。
//
// st 必须是 App 的字段（生命周期与 App 相同），由调用方通过 track 登记。
func Load[T any](a *App, st *Loaded[T], fetch func(ctx context.Context) (T, error)) {
	gen, snapshot := beginLoad(a, st)
	a.async(func() {
		var data T
		err := a.callBound(context.Background(), snapshot, func(ctx context.Context) error {
			var fetchErr error
			data, fetchErr = fetch(ctx)
			return fetchErr
		})
		publishLoad(a, st, gen, snapshot, data, err)
	})
}

const compositeLoadTimeout = 2 * time.Minute

// loadCall 是绑定同一会话身份的授权调用；每个叶请求仍由 callBound 负责
// 令牌注入、单飞刷新与最多一次重试。
type loadCall func(context.Context, func(context.Context) error) error

// loadComposite 为 Balance/Credits/Usage 等多请求读取划分预算：整体最多
// budget，每个叶请求独立最多 portCallTimeout，且显式上游期限始终优先。
// 后页 401 只重试该页；任何错误/超时只发布错误，不发布部分数据。
func loadComposite[T any](a *App, st *Loaded[T], budget time.Duration, fetch func(context.Context, loadCall) (T, error)) {
	gen, snapshot := beginLoad(a, st)
	a.async(func() {
		taskCtx, cancelTask := context.WithTimeout(context.Background(), budget)
		defer cancelTask()
		call := func(parent context.Context, fn func(context.Context) error) error {
			requestCtx, cancelRequest := context.WithTimeout(parent, portCallTimeout)
			defer cancelRequest()
			return a.callBound(requestCtx, snapshot, fn)
		}
		data, err := fetch(taskCtx, call)
		if err == nil {
			err = taskCtx.Err()
		}
		if err != nil {
			var zero T // 首次失败也不把已读页/半份会员数据提交给视图。
			data = zero
		}
		publishLoad(a, st, gen, snapshot, data, err)
	})
}

func beginLoad[T any](a *App, st *Loaded[T]) (uint64, sessionSnapshot) {
	st.status = StatusLoading
	st.err = nil
	st.gen++
	snapshot, _ := a.loadSession()
	return st.gen, snapshot
}

func publishLoad[T any](a *App, st *Loaded[T], gen uint64, snapshot sessionSnapshot, data T, err error) {
	slot := slotOf[T]{app: a, st: st}
	a.publish(func() { slot.apply(loadResult[T]{epoch: snapshot.epoch, gen: gen, data: data, err: err}) })
}

// slotOf 装载结果落槽的闭包集合（泛型不能写方法，借结构体携带类型）。
type slotOf[T any] struct {
	app *App
	st  *Loaded[T]
}

// apply 在主线程落槽：会话身份或世代号过期则丢弃。
func (s slotOf[T]) apply(result loadResult[T]) bool {
	if result.gen != s.st.gen || !s.app.sessionCurrent(result.epoch) {
		return false
	}
	if s.app.phase != PhaseAuthenticated {
		return false // 已登出/会话失效：页面状态已被重置
	}
	if result.err == nil {
		s.st.data = result.data
		s.st.settled = true
	} else if !s.st.settled {
		// 首次失败可保留诊断载荷，但 HasData 仍为 false；已有成功快照时
		// 绝不拿部分失败载荷覆盖它。
		s.st.data = result.data
	}
	s.st.err = result.err
	if result.err != nil {
		s.st.status = StatusError
	} else {
		s.st.status = StatusReady
	}
	return true
}
