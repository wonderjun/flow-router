package apikeys

import (
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	domainapikey "flow-router/internal/domain/apikey"
	"flow-router/internal/domain/catalog"
	"flow-router/internal/ports"
	"flow-router/internal/views/kit"
)

// Build 构建 API Key 管理页：页头、加载/失败/空态、可滚动密钥列表和对话框。
func Build(c *ui.Context, model Model, state *State, secret string, actions Actions, now time.Time, loc *time.Location) {
	ui.Scroll(c.Key("apikeys-page-scroll")).Fill().MinWidth(0).TrackScroll(&state.Scroll).Children(func() {
		ui.Column(c).FillWidth().MinWidth(0).Gap(16).Children(func() {
			kit.PageHeader(c, "API Key 管理", "", func() {
				ui.Button(c, "刷新").Disabled(model.KeyLoading || model.Busy != MutationNone).OnClick(actions.Refresh)
				ui.PrimaryButton(c, "创建密钥").Disabled(model.KeyLoading || model.Busy != MutationNone).OnClick(actions.OpenCreate)
			})
			kit.ConsumeToast(c, "apikeys-toast", &state.Toast)
			if model.GroupErr != nil {
				kit.Alert(c, kit.ToneWarning, "授权目录加载失败："+ports.ErrorMessage(model.GroupErr)+"。已显示授权不会被修改。", nil)
				ui.Button(c, "重试授权目录").OnClick(actions.RetryGroups)
			}
			buildKeyResults(c, model, state, actions, now, loc)
		})
	})
	buildConfirm(c, model, state, actions)
	buildFormDialogs(c, model, state, actions, now, loc)
	buildExamplesDialog(c, state, actions)
	buildSecretDialog(c, state, secret, actions)
}

func buildKeyResults(c *ui.Context, model Model, state *State, actions Actions, now time.Time, loc *time.Location) {
	switch {
	case model.KeyErr != nil && !model.KeyHasData:
		kit.Card(c, func() { kit.ErrorState(c, "密钥加载失败："+ports.ErrorMessage(model.KeyErr), actions.RetryKeys) })
	case model.KeyLoading && !model.KeyHasData:
		kit.Card(c, func() { kit.LoadingState(c, "正在加载密钥与授权目录…") })
	case model.KeyReady && len(model.Keys) == 0:
		kit.Card(c, func() {
			kit.EmptyState(c, "还没有 API Key", "创建密钥并至少授权一个分组后即可调用模型")
		})
	default:
		if model.KeyErr != nil {
			kit.ToastOnChange(c, "apikeys-refresh-err", "刷新失败，当前保留上一次列表："+ports.ErrorMessage(model.KeyErr), true, "重试", actions.RetryKeys)
		} else if model.KeyLoading {
			kit.ToastOnChange(c, "apikeys-refreshing", "正在刷新，当前保留上一次列表。", false, "", nil)
		}
		buildKeyList(c, model, state, actions, now, loc)
	}
}

func buildKeyList(c *ui.Context, model Model, state *State, actions Actions, now time.Time, loc *time.Location) {
	keys := model.Keys
	state.Rows.Key = func(i int) any { return keys[i].KeyID }
	state.Rows.Label = func(i int) string { return keys[i].Name + " " + keys[i].KeyPrefix }
	kit.Card(c, func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(12).Children(func() {
			ui.Column(c).Grow(1).Gap(2).Children(func() {
				kit.SectionTitle(c, "全部密钥")
				ui.Text(c, fmt.Sprintf("共 %d 个", len(keys))).FontSize(12).TextColor(c.Theme().TextMuted)
			})
			kit.Badge(c, "仅前缀", kit.ToneInfo)
		})
		ui.List(c, &state.Rows, len(keys), func(i int) {
			buildKeyRow(c, keys[i], model, actions, now, loc)
		}).Label("API 密钥元数据列表").FillWidth().MinWidth(0).Height(keyListHeight(c, len(keys))).ItemKey(state.Rows.Key)
	})
}

// keyListHeight 列表高度随窗口自适应，但密钥很少时收缩到内容高，不在
// 卡片里留大片空白。行高按 buildKeyRow 实测结构（多行文本 + 按钮行 +
// 行距与内边距）约 172px 估计，残留误差在几像素内。
func keyListHeight(c *ui.Context, n int) float32 {
	height := kit.DataAreaHeight(c, 120, 520, 0.45)
	if content := float32(n)*172 + 8; content < height {
		height = content
	}
	return height
}

func buildKeyRow(c *ui.Context, key domainapikey.Key, model Model, actions Actions, now time.Time, loc *time.Location) {
	t := c.Theme()
	status := domainapikey.ResolveStatus(key, now)
	disabled := model.Busy != MutationNone || model.KeyLoading
	ui.Column(c.Key("key-"+key.KeyID)).FillWidth().MinWidth(0).Gap(8).Padding(12, 4).
		BorderWidth(0, 0, 1, 0).BorderColor(t.Border).Children(func() {
		ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(8).Children(func() {
			ui.Icon(c, kit.KeyRound).TextColor(t.TextMuted)
			ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
				ui.Row(c).Wrap().AlignItems(ui.Center).Gap(8).Children(func() {
					ui.Text(c, key.Name).FontSize(14).Bold()
					kit.Badge(c, string(status), statusTone(status))
					ui.Text(c, key.KeyPrefix).FontSize(12).TextColor(t.TextMuted)
				})
				ui.Text(c, descriptionText(key.Description)).FontSize(12).TextColor(t.TextMuted)
			})
		})
		ui.Text(c, "授权分组："+groupText(key.PlatformGroupIDs, model.Groups)).FontSize(12)
		ui.Row(c).FillWidth().Wrap().Gap(14).Children(func() {
			ui.Column(c).Grow(1).MinWidth(150).Gap(3).Children(func() {
				ui.Text(c, "积分："+creditText(key)).FontSize(12).Bold()
				if percent, ok := domainapikey.UsagePercent(key); ok {
					kit.Progress(c, float64(percent))
					ui.Text(c, fmt.Sprintf("已用 %d%%", percent)).FontSize(12).TextColor(t.TextMuted)
				} else {
					ui.Text(c, "未限制").FontSize(12).TextColor(t.TextMuted)
				}
			})
			ui.Column(c).Grow(1).MinWidth(180).Gap(3).Children(func() {
				ui.Text(c, "到期："+ExpiryHint(key.ExpireAt, loc)).FontSize(12)
				ui.Text(c, "最近使用："+lastUsedText(key.LastUsedAt, loc)).FontSize(12).TextColor(t.TextMuted)
			})
		})
		ui.Row(c).FillWidth().Wrap().Gap(8).Children(func() {
			ui.Button(c, "编辑").Disabled(disabled || key.Status != domainapikey.StatusActive).OnClick(func() { actions.OpenEdit(key.KeyID) })
			ui.Button(c, "调用示例").Disabled(disabled).OnClick(func() { actions.OpenExamples(key.KeyID) })
			ui.Button(c, "同步到 Agent").Disabled(disabled || status != domainapikey.DisplayActive).OnClick(func() { actions.Sync(key.KeyID) })
			kit.DangerButton(c, "撤销").Disabled(disabled || key.Status != domainapikey.StatusActive).OnClick(func() { actions.AskRevoke(key.KeyID) })
			kit.DangerButton(c, "删除").Disabled(disabled).OnClick(func() { actions.AskDelete(key.KeyID) })
		})
	})
}

func statusTone(status domainapikey.DisplayStatus) kit.Tone {
	switch status {
	case domainapikey.DisplayExpired:
		return kit.ToneWarning
	case domainapikey.DisplayRevoked:
		return kit.ToneDanger
	default:
		return kit.ToneSuccess
	}
}

func descriptionText(value string) string {
	if strings.TrimSpace(value) == "" {
		return "无描述"
	}
	return value
}

func creditText(key domainapikey.Key) string {
	used := key.CreditUsed
	if used == "" {
		used = "0"
	}
	if key.CreditLimit == nil || strings.TrimSpace(*key.CreditLimit) == "" {
		return "已用 " + used + " · 未限制"
	}
	return "已用 " + used + " · 上限 " + *key.CreditLimit
}

func lastUsedText(value *time.Time, loc *time.Location) string {
	if value == nil {
		return "从未使用"
	}
	t := *value
	if loc != nil {
		t = t.In(loc)
	}
	return t.Format("2006-01-02 15:04")
}

func groupText(ids []string, groups []catalog.Group) string {
	if len(ids) == 0 {
		return "无授权"
	}
	names := make(map[string]string, len(groups))
	for _, group := range groups {
		name := group.GroupName
		if name == "" {
			name = group.GroupCode
		}
		names[group.PlatformGroupID] = name
	}
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		name := names[id]
		if name == "" {
			name = id + "（目录外/已停用）"
		}
		out = append(out, name)
	}
	return strings.Join(out, "、")
}
