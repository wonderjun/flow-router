package app

import (
	"context"

	"flow-router/internal/domain/catalog"
	"flow-router/internal/views/models"
)

// modelsPageState 是 App 持有的模型页状态：目录数据槽与控件状态一起登记，
// 登出/会话失效时整体重置；页面只读不写，无 mutation 代次。
type modelsPageState struct {
	data Loaded[[]catalog.Model]
	view models.State
}

func (p *modelsPageState) resetPage() { *p = modelsPageState{} }

func (a *App) enterModels() {
	a.loadModels()
}

func (a *App) refreshModels() {
	if a.phase != PhaseAuthenticated {
		return
	}
	a.loadModels()
}

func (a *App) loadModels() {
	st := &a.modelsPage.data
	if a.phase != PhaseAuthenticated || st.Status() == StatusLoading {
		return
	}
	gen, snapshot := beginLoad(a, st)
	a.async(func() {
		var list []catalog.Model
		err := a.callBound(context.Background(), snapshot, func(ctx context.Context) error {
			var callErr error
			list, callErr = a.gateway.Models(ctx)
			return callErr
		})
		slot := slotOf[[]catalog.Model]{app: a, st: st}
		a.publish(func() {
			slot.apply(loadResult[[]catalog.Model]{epoch: snapshot.epoch, gen: gen, data: list, err: err})
		})
	})
}

func (a *App) modelsModel() models.Model {
	st := &a.modelsPage.data
	return models.Model{
		Models:  st.Data(),
		Loading: st.Status() == StatusLoading,
		Ready:   st.Status() == StatusReady,
		HasData: st.HasData(),
		Err:     st.Err(),
	}
}

func (a *App) modelsActions() models.Actions {
	return models.Actions{
		Refresh: a.refreshModels,
		Retry:   a.loadModels,
		OnCopy:  a.copyModelsText,
	}
}

// copyModelsText 复制 ModelKey 等到剪贴板（参考 API Key 页的复制接线）：
// 后台写剪贴板，结果回到主线程仅在仍在模型页时反馈轻提示。
func (a *App) copyModelsText(text string) {
	if text == "" || a.system == nil {
		return
	}
	epoch := a.currentEpoch()
	a.async(func() {
		err := a.system.WriteClipboard(text)
		a.publishIf(epoch, func() {
			if a.activeRoute != RouteModels {
				return
			}
			if err != nil {
				a.modelsPage.view.Toast.ShowError("复制失败，请手动复制")
			} else {
				a.modelsPage.view.Toast.Show("已复制到剪贴板")
			}
		})
	})
}
