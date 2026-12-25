package agentsync

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"

	"flow-router/internal/domain/apikey"
	"flow-router/internal/domain/catalog"
	"flow-router/internal/ports"
	"flow-router/internal/views/kit"
)

// agentDisplay 是行内展示口径（图标 + 中文显示名）的单点定义，下标即
// ports.AgentOrder 下标。jushu 与 zcode 没有品牌图标，用 Monogram 首字母。
type agentDisplay struct {
	name   string
	brand  *ui.SVG
	letter string // brand 为空时的 Monogram 首字母
}

var agentDisplays = []agentDisplay{
	{name: "Jushu 聚数", letter: "聚"},
	{name: "WorkBuddy", brand: kit.BrandWorkBuddy},
	{name: "Codex", brand: kit.BrandOpenAI},
	{name: "Kimi Code", brand: kit.BrandKimi},
	{name: "OpenCode", brand: kit.BrandOpenCode},
	{name: "MiniMax Code", brand: kit.BrandMiniMax},
	{name: "Qoder", brand: kit.BrandQoder},
	{name: "ZCode", letter: "Z"},
}

func displayOf(agent int) agentDisplay {
	if agent < 0 || agent >= len(agentDisplays) {
		return agentDisplay{name: "Agent " + strconv.Itoa(agent), letter: "?"}
	}
	return agentDisplays[agent]
}

// Build 构建原生简体中文 Agent 同步页。所有 IO 状态与开关状态均由 app 层投影。
func Build(c *ui.Context, model Model, state *State, actions Actions) {
	ui.Scroll(c.Key("agent-sync-scroll")).Fill().MinWidth(0).TrackScroll(&state.Scroll).Children(func() {
		ui.Column(c).FillWidth().MinWidth(0).Gap(16).Children(func() {
			kit.PageHeader(c, "Agent 同步", "", func() {
				kit.RefreshButton(c, "刷新目录", model.Busy != BusyNone, actions.Refresh)
			})
			if model.DataErr != nil {
				kit.ToastOnChange(c, "agentsync-data-err", "密钥或模型目录加载失败："+ports.ErrorMessage(model.DataErr), true, "", nil)
			}
			if model.OperationErr != "" {
				kit.ToastOnChange(c, "agentsync-op-err", model.OperationErr, true, "", nil)
			}
			if model.Notice != "" {
				kit.ToastOnChange(c, "agentsync-notice", model.Notice, false, "", nil)
			}
			if !model.Wired {
				kit.Alert(c, kit.ToneWarning, "开关状态存储未装配，无法接入 Agent。", nil)
			}
			if model.DataLoading && !model.DataReady {
				kit.Card(c, func() { kit.LoadingState(c, "正在加载当前账号的密钥元数据与模型目录…") })
			} else if model.DataErr != nil && len(model.Keys) == 0 {
				kit.Card(c, func() { kit.ErrorState(c, "暂时无法加载同步目录", actions.Retry) })
			}
			if model.DataReady || len(model.Keys) > 0 || len(model.Models) > 0 {
				buildSelection(c, model, state, actions)
			}
			buildAgentList(c, model, actions)
		})
	})
}

func buildSelection(c *ui.Context, model Model, state *State, actions Actions) {
	t := c.Theme()
	disabled := model.Busy != BusyNone || !model.DataReady
	kit.Card(c, func() {
		kit.SectionTitle(c, "API Key 与模型")
		ui.Field(c, "API Key", func() {
			labels := keyDisplayLabels(model.Keys)
			options := make([]string, 0, len(model.Keys))
			for _, key := range model.Keys {
				options = append(options, labels[key.KeyID])
			}
			slot := ui.Local(ui.Box(c), "key-select-slot", func() string { return labels[state.KeyID] })
			if slot != nil {
				want := labels[state.KeyID]
				if *slot != want && slices.Contains(options, want) {
					*slot = want
				}
				ui.Select(c, slot, options).Disabled(disabled).OnChange(func() {
					actions.SelectKey(keyIDForDisplay(model.Keys, labels, *slot))
				})
			}
		})
		if model.KeyInvalid != "" {
			ui.Text(c, model.KeyInvalid).FontSize(12).TextColor(t.Warning)
		}
		if model.Key != nil {
			ui.Text(c, "当前密钥："+model.Key.Name).FontSize(12).Bold()
			kit.Note(c, "前缀："+model.Key.KeyPrefix+"；授权分组："+groupNames(model.Key.PlatformGroupIDs, model.Models))
		}
		if model.SecretMissing {
			buildSecretBackfill(c, model, actions)
		} else if model.RequestHint != "" {
			ui.Text(c, model.RequestHint).FontSize(12).TextColor(t.Warning)
		}
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
			kit.SectionTitle(c, "OpenAI Chat Completions 模型")
			ui.Button(c, "全选可用模型").Disabled(disabled || len(model.Models) == 0).OnClick(func() { actions.SetAllModels(true) })
			ui.Button(c, "清空模型选择").Disabled(disabled || len(state.ModelIDs) == 0).OnClick(func() { actions.SetAllModels(false) })
		})
		if len(model.Models) == 0 {
			kit.EmptyState(c, "没有可同步模型", "请选择有有效授权的密钥，或刷新模型目录后重试")
		} else {
			models := model.Models
			state.Models.Key = func(i int) any { return models[i].ModelKey }
			height := kit.DataAreaHeight(c, 160, 420, 0.38)
			if content := float32(len(models))*28 + 8; content < height {
				height = content
			}
			ui.List(c, &state.Models, len(models), func(i int) {
				m := models[i]
				checked := slices.Contains(state.ModelIDs, m.ModelKey)
				ui.Row(c).FillWidth().Padding(4, 6).Children(func() {
					ui.Checkbox(c, &checked, m.ModelName+" · "+m.ModelKey).
						Disabled(disabled).OnClick(func() { actions.ToggleModel(m.ModelKey, checked) })
				})
			}).Label("可同步模型目录").FillWidth().Height(height).ItemKey(state.Models.Key)
		}
		if len(state.ModelIDs) == 0 && model.DataReady {
			ui.Text(c, "当前未选择模型：接入开关需要至少选择一个模型。").FontSize(12).TextColor(t.Warning)
		} else if len(state.ModelIDs) > 1 {
			kit.Note(c, "Codex 仅写入首个选中模型作为默认模型，其余模型可在 Codex 内通过 /model 切换。")
		}
	})
}

func keyDisplayLabels(keys []apikey.Key) map[string]string {
	base := make(map[string]int, len(keys))
	for _, key := range keys {
		base[key.Name+" · "+key.KeyPrefix]++
	}
	out := make(map[string]string, len(keys))
	for _, key := range keys {
		label := key.Name + " · " + key.KeyPrefix
		if base[label] > 1 {
			label += "（" + key.KeyID + "）"
		}
		out[key.KeyID] = label
	}
	return out
}

func keyIDForDisplay(keys []apikey.Key, labels map[string]string, value string) string {
	for _, key := range keys {
		if labels[key.KeyID] == value {
			return key.KeyID
		}
	}
	return value
}

func buildAgentList(c *ui.Context, model Model, actions Actions) {
	kit.Card(c, func() {
		kit.SectionTitle(c, "Agent 列表")
		if !model.Wired {
			kit.Note(c, "开关状态存储未装配：以下开关全部禁用。")
		}
		for _, tg := range model.Targets {
			buildAgentRow(c, model, tg, actions)
		}
	})
}

// buildAgentRow 单行 Agent：品牌图标（或 Monogram）+ 显示名 + 状态副标题 +
// 右侧开关；行内展开冲突、覆盖勾选、错误与写入结果。开关布尔是派生值
// （连接记录 / 在途写入方向），点击后在 OnClick 里写回本地副本再交给动作裁决。
func buildAgentRow(c *ui.Context, model Model, tg Target, actions Actions) {
	t := c.Theme()
	disp := displayOf(tg.Agent)
	ui.Column(c.Key("agent-row-"+strconv.Itoa(tg.Agent))).FillWidth().MinWidth(0).Gap(2).Padding(6, 0).Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(10).Children(func() {
			if disp.brand != nil {
				ui.Icon(c, disp.brand).Size(24, 24)
			} else {
				kit.Monogram(c, disp.letter)
			}
			ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
				ui.Text(c, disp.name).FontSize(13).Bold().SingleLine()
				subtitle, color := agentSubtitle(tg, model, t)
				if tg.Connected && !tg.Writing {
					ui.Row(c).AlignItems(ui.Center).Gap(5).Children(func() {
						connectedDot(c)
						ui.Text(c, subtitle).FontSize(12).TextColor(color)
					})
				} else {
					ui.Text(c, subtitle).FontSize(12).TextColor(color)
				}
			})
			writing := tg.Writing
			on := tg.Connected
			if writing {
				on = tg.WritingOn
			}
			sw := ui.Switch(c, &on).Label(disp.name).Disabled(!model.Wired || model.Busy != BusyNone)
			sw.OnClick(func() {
				on = !tg.Connected
				if actions.ToggleAgent != nil {
					actions.ToggleAgent(tg.Agent, !tg.Connected)
				}
			})
		})
		if len(tg.Conflicts) > 0 {
			ui.Text(c, "冲突项（默认保留）："+strings.Join(tg.Conflicts, "、")).FontSize(12).TextColor(t.Warning)
			checked := tg.OverwriteAllowed
			ui.Checkbox(c, &checked, "允许覆盖未托管配置项").Disabled(model.Busy != BusyNone).
				OnClick(func() { actions.AllowOverwrite(tg.Agent, checked) })
			kit.Note(c, "勾选覆盖后重新打开开关即可写入。")
		}
		if tg.Err != "" {
			ui.Text(c, tg.Err).FontSize(12).TextColor(t.Danger)
		}
		if r := tg.Result; r != nil {
			if r.Applied {
				if r.On {
					ui.Text(c, fmt.Sprintf("已写入 · 新增 %d · 更新 %d · 删除 %d", r.Added, r.Updated, r.Removed)).FontSize(12).Bold()
				} else {
					ui.Text(c, fmt.Sprintf("已移除托管项 · 删除 %d", r.Removed)).FontSize(12).Bold()
				}
				if r.BackupPath != "" {
					ui.Text(c, "备份路径："+r.BackupPath).FontSize(12).TextColor(t.TextMuted)
				}
			} else if r.On {
				ui.Text(c, "目标配置已与所选一致，视为已接入。").FontSize(12).TextColor(t.TextMuted)
			} else {
				ui.Text(c, "目标没有本应用托管项，连接记录已移除。").FontSize(12).TextColor(t.TextMuted)
			}
		}
	})
}

// agentSubtitle 状态副标题单行：绿点「已接入 · N 个模型 · 路径」、未接入
// （含检测到已有配置）、检查中/失败与密钥明文缺失。连接中的行优先显示接入
// 状态；密钥明文缺失仅在未接入的行提示。
func agentSubtitle(tg Target, model Model, t *ui.Theme) (string, ui.Color) {
	switch {
	case tg.InspectLoading:
		return "正在检查…", t.TextMuted
	case tg.InspectErr != nil:
		return "检查失败：" + ports.ErrorMessage(tg.InspectErr), t.Danger
	case tg.Writing:
		if tg.WritingOn {
			return "正在接入…", t.TextMuted
		}
		return "正在移除…", t.TextMuted
	case tg.Connected:
		path := tg.ConnectedPath
		if path == "" {
			path = tg.Path
		}
		return "已接入 · " + strconv.Itoa(tg.ConnectedModels) + " 个模型 · " + path, t.TextMuted
	case model.SecretMissing:
		return "密钥明文不在本机", t.Warning
	case tg.Known && tg.Exists:
		return "未接入（检测到已有配置 " + tg.Path + "）", t.TextMuted
	default:
		return "未接入", t.TextMuted
	}
}

// connectedDot 已接入行名前缀的绿点（在副标题里用色块不便，用小圆点元素）。
func connectedDot(c *ui.Context) ui.Element {
	return ui.Box(c).Size(6, 6).Radius(3).Background(c.Theme().Success)
}

func buildSecretBackfill(c *ui.Context, model Model, actions Actions) {
	if model.Key == nil {
		return
	}
	t := c.Theme()
	ui.Text(c, "该密钥明文不在本机，补录后即可同步。").FontSize(12).TextColor(t.Warning)
	saving := model.Busy == BusySavingSecret
	slot := ui.Local(ui.Box(c), "secret-input-slot-"+model.Key.KeyID, func() string { return "" })
	if slot != nil {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
			ui.TextInput(c, slot).Password().Placeholder("粘贴 " + model.Key.KeyPrefix).Grow(1).Disabled(model.Busy != BusyNone)
			label := "保存明文"
			if saving {
				label = "保存中…"
			}
			ui.PrimaryButton(c, label).Disabled(model.Busy != BusyNone || strings.TrimSpace(*slot) == "").OnClick(func() {
				value := *slot
				*slot = ""
				actions.SaveSecret(value)
			})
		})
	}
	kit.Note(c, "明文只在创建时显示一次；没有明文时，可在 API Key 页新建密钥（会自动存入本机保险库）。")
}

func groupNames(ids []string, models []catalog.Model) string {
	names := make(map[string]string)
	for _, m := range models {
		for _, g := range m.Groups {
			names[g.PlatformGroupID] = g.GroupName
		}
	}
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		if names[id] == "" {
			out = append(out, id)
		} else {
			out = append(out, names[id])
		}
	}
	if len(out) == 0 {
		return "无"
	}
	return strings.Join(out, "、")
}
