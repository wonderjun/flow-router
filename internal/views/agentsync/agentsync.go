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

var agentOptions = func() []string {
	out := make([]string, 0, len(ports.AgentOrder))
	for _, kind := range ports.AgentOrder {
		out = append(out, string(kind))
	}
	return out
}()

// Build 构建原生简体中文 Agent 同步页。所有 IO 状态均由 app 层投影。
func Build(c *ui.Context, model Model, state *State, actions Actions) {
	ui.Scroll(c.Key("agent-sync-scroll")).Fill().MinWidth(0).TrackScroll(&state.Scroll).Children(func() {
		ui.Column(c).FillWidth().MinWidth(0).Gap(16).Children(func() {
			kit.PageHeader(c, "Agent 同步", "", func() {
				kit.RefreshButton(c, "刷新目录", model.Busy != BusyNone, actions.Refresh)
			})
			if model.DataErr != nil {
				kit.Alert(c, kit.ToneDanger, "密钥或模型目录加载失败："+ports.ErrorMessage(model.DataErr), nil)
			}
			if model.DataLoading && !model.DataReady {
				kit.Card(c, func() { kit.LoadingState(c, "正在加载当前账号的密钥元数据与模型目录…") })
			} else if model.DataErr != nil && len(model.Keys) == 0 {
				kit.Card(c, func() { kit.ErrorState(c, "暂时无法加载同步目录", actions.Retry) })
			}
			if model.DataReady || len(model.Keys) > 0 || len(model.Models) > 0 {
				buildSelection(c, model, state, actions)
				buildTarget(c, model, state, actions)
				buildPreview(c, model, state, actions)
			}
			buildHistory(c, model)
		})
	})
	buildConfirm(c, model, state, actions)
	buildPreviewModal(c, model, state, actions)
}

func buildSelection(c *ui.Context, model Model, state *State, actions Actions) {
	t := c.Theme()
	disabled := model.Busy != BusyNone || !model.DataReady
	kit.Card(c, func() {
		kit.SectionTitle(c, "1. 选择密钥与模型")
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
			anyExists := slices.ContainsFunc(model.Targets, func(tg Target) bool { return tg.Known && tg.Exists })
			if anyExists {
				ui.Text(c, "当前未选择模型：生成预览将清空已有托管项，请逐项核对删除清单后确认。").FontSize(12).TextColor(t.Warning)
			} else {
				ui.Text(c, "当前未选择模型：不会创建空配置；已有配置可显式预览清空托管项。").FontSize(12).TextColor(t.Warning)
			}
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

func buildTarget(c *ui.Context, model Model, state *State, actions Actions) {
	kit.Card(c, func() {
		kit.SectionTitle(c, "2. 选择 Agent")
		ui.Row(c).FillWidth().Wrap().Gap(16).Children(func() {
			for i := range agentOptions {
				checked := slices.Contains(state.Agents, i)
				ui.Checkbox(c.Key("agent-check-"+strconv.Itoa(i)), &checked, agentOptions[i]).
					Disabled(model.Busy != BusyNone).OnClick(func() { actions.SelectAgent(i, checked) })
			}
		})
		for _, tg := range model.Targets {
			buildTargetInspectRow(c, tg)
		}
		if len(model.Targets) == 0 && model.DataReady {
			kit.Alert(c, kit.ToneWarning, "请选择至少一个目标 Agent。", nil)
		}
	})
}

func buildTargetInspectRow(c *ui.Context, tg Target) {
	t := c.Theme()
	switch {
	case tg.InspectLoading:
		ui.Text(c, tg.Kind+"：正在检查…").FontSize(12).TextColor(t.TextMuted)
	case tg.InspectErr != nil:
		ui.Text(c, tg.Kind+"：检查失败："+ports.ErrorMessage(tg.InspectErr)).FontSize(12).TextColor(t.Danger)
	case tg.Known:
		status := "目标配置不存在"
		if tg.Exists {
			status = "目标配置已存在"
		}
		ui.Text(c, tg.Kind+"："+tg.Path+" · "+status).FontSize(12)
	default:
		ui.Text(c, tg.Kind+"：目标状态尚未就绪。").FontSize(12).TextColor(t.TextMuted)
	}
}

func buildPreview(c *ui.Context, model Model, state *State, actions Actions) {
	t := c.Theme()
	kit.Card(c, func() {
		kit.SectionTitle(c, "3. 预览并确认")
		if model.Busy == BusyPlanning {
			kit.LoadingState(c, "正在生成只读预览…")
		}
		if model.OperationErr != "" {
			kit.Alert(c, kit.ToneDanger, model.OperationErr, nil)
		}
		if model.Notice != "" {
			kit.Alert(c, kit.ToneInfo, model.Notice, nil)
		}
		if codexHintVisible(state) {
			kit.Note(c, "Codex 仅写入首个选中模型作为默认模型，其余模型可在 Codex 内通过 /model 切换。")
		}
		if model.SecretMissing {
			buildSecretBackfill(c, model, actions)
		} else if model.RequestHint != "" {
			ui.Text(c, model.RequestHint).FontSize(12).TextColor(t.Warning)
		}
		for _, tg := range model.Targets {
			buildTargetPreview(c, model, tg, actions)
		}
		ui.Row(c).FillWidth().Wrap().Gap(8).Children(func() {
			ui.Button(c, "生成预览").Disabled(!model.CanPlan).OnClick(actions.Plan)
			ui.PrimaryButton(c, "确认写入…").Disabled(!model.CanApply).OnClick(actions.AskApply)
		})
	})
}

func codexHintVisible(state *State) bool {
	return len(state.ModelIDs) > 1 && slices.Contains(state.Agents, 2)
}

func buildTargetPreview(c *ui.Context, model Model, tg Target, actions Actions) {
	t := c.Theme()
	ui.Column(c.Key("agent-target-preview-"+strconv.Itoa(tg.Agent))).FillWidth().MinWidth(0).Gap(4).Padding(6, 0).Children(func() {
		path := tg.Path
		if path == "" && tg.Preview != nil {
			path = tg.Preview.Path
		}
		ui.Text(c, tg.Kind+"："+path).FontSize(12).Bold()
		if tg.Err != "" {
			ui.Text(c, tg.Err).FontSize(12).TextColor(t.Danger)
		}
		if p := tg.Preview; p != nil {
			diffRow(c, "新增", p.Added)
			diffRow(c, "更新", p.Updated)
			diffRow(c, "删除托管项", p.Removed)
			if p.AvailableModelsChanged {
				ui.Text(c, "可用模型清单也将更新。").FontSize(12).TextColor(t.TextMuted)
			}
			if PreviewEmpty(p) {
				kit.Alert(c, kit.ToneInfo, "预览没有差异，无需写入。", nil)
			}
			if len(p.Removed) > 0 {
				kit.Alert(c, kit.ToneWarning, "最终确认将删除以上本应用托管项；预览无差异时不会写入。", nil)
			}
			if len(p.Conflicts) > 0 {
				ui.Text(c, "冲突项（默认保留）："+strings.Join(p.Conflicts, "、")).FontSize(12).TextColor(t.Warning)
				checked := tg.OverwriteAllowed
				ui.Checkbox(c, &checked, "允许覆盖 "+tg.Kind+" 的未托管配置项").Disabled(model.Busy != BusyNone).
					OnClick(func() { actions.AllowOverwrite(tg.Agent, checked) })
			}
			if len(p.Files) > 0 {
				ui.Button(c, "查看配置").Disabled(model.Busy != BusyNone).OnClick(actions.ShowPreview)
			}
		}
		if tg.Skipped != "" {
			ui.Text(c, tg.Skipped).FontSize(12).TextColor(t.Warning)
		}
		if r := tg.Result; r != nil {
			ui.Text(c, fmt.Sprintf("已写入 · 新增 %d · 更新 %d · 删除 %d", r.Added, r.Updated, r.Removed)).FontSize(12).Bold()
			if r.BackupPath != "" {
				ui.Text(c, "备份路径："+r.BackupPath).FontSize(12).TextColor(t.TextMuted)
			}
		}
	})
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

func buildHistory(c *ui.Context, model Model) {
	if len(model.History) == 0 {
		return
	}
	kit.Card(c, func() {
		kit.SectionTitle(c, "本会话同步记录")
		for _, r := range model.History {
			ui.Text(c, r.At.Format("15:04:05")+" · "+r.Agent+" · "+r.KeyID+" · 新增 "+fmt.Sprint(r.Added)+" / 更新 "+fmt.Sprint(r.Updated)+" / 删除 "+fmt.Sprint(r.Removed)).FontSize(12)
			ui.Text(c, r.Path).FontSize(12).TextColor(c.Theme().TextMuted)
		}
	})
}

func buildConfirm(c *ui.Context, model Model, state *State, actions Actions) {
	if !state.ConfirmOpen {
		return
	}
	pending := model.Busy == BusyApplying
	open := state.ConfirmOpen
	modal := ui.Modal(c, &open, func() {
		ui.Text(c, "确认写入全局配置").FontSize(18).Bold()
		ui.Scroll(c).FillWidth().MaxHeight(390).Children(func() {
			needWarn := false
			for _, tg := range model.Targets {
				p := tg.Preview
				if p == nil {
					continue
				}
				if len(p.Conflicts) > 0 && !tg.OverwriteAllowed {
					ui.Text(c, tg.Kind+"：本次跳过（存在未托管冲突项且未勾选覆盖）").FontSize(12).TextColor(c.Theme().Warning)
					continue
				}
				if PreviewEmpty(p) {
					continue
				}
				path := p.Path
				if path == "" {
					path = tg.Path
				}
				ui.Text(c, fmt.Sprintf("%s → %s：新增 %d · 更新 %d · 删除 %d", tg.Kind, path, len(p.Added), len(p.Updated), len(p.Removed))).FontSize(12).Bold()
				diffRow(c, "本次删除", p.Removed)
				if tg.OverwriteAllowed {
					diffRow(c, "覆盖冲突", p.Conflicts)
				}
				if len(p.Removed) > 0 || (len(p.Conflicts) > 0 && tg.OverwriteAllowed) {
					needWarn = true
				}
			}
			if needWarn {
				kit.Alert(c, kit.ToneWarning, "删除与覆盖后果已在预览中逐项列出；确认后才会提交。", nil)
			}
		})
		ui.Row(c).FillWidth().Justify(ui.End).Wrap().Gap(8).Children(func() {
			ui.Button(c, "取消").Disabled(pending).OnClick(actions.CancelApply)
			label := "确认写入"
			if pending {
				label = "写入进行中…"
			}
			ui.PrimaryButton(c, label).Disabled(pending || !model.CanApply).OnClick(actions.ConfirmApply)
		})
	})
	modal.Width(620).MaxWidth(880)
	if modal.Dismissed() {
		open = state.ConfirmOpen
		if !pending {
			actions.CancelApply()
		}
	}
}

// buildPreviewModal 只渲染 Preview.Files[].Content（将写入文件的原文，允许含 apiKey 明文），
// 不读取任何其他明文来源，也不把原文写入 State、notice、opErr 或 history。
func buildPreviewModal(c *ui.Context, model Model, state *State, actions Actions) {
	if !state.PreviewOpen {
		return
	}
	open := state.PreviewOpen
	modal := ui.Modal(c, &open, func() {
		ui.Text(c, "配置预览").FontSize(18).Bold()
		ui.Scroll(c).FillWidth().MaxHeight(480).Children(func() {
			for _, tg := range model.Targets {
				if tg.Preview == nil {
					continue
				}
				for _, file := range tg.Preview.Files {
					ui.Text(c, tg.Kind+"："+file.Path).FontSize(12).Bold()
					ui.Text(c, file.Content).Font("monospace").FontSize(11)
				}
			}
		})
		ui.Row(c).FillWidth().Justify(ui.End).Wrap().Gap(8).Children(func() {
			ui.Button(c, "关闭").OnClick(actions.ClosePreview)
		})
	})
	modal.Width(760).MaxWidth(960)
	if modal.Dismissed() {
		open = state.PreviewOpen
		actions.ClosePreview()
	}
}

func diffRow(c *ui.Context, label string, ids []string) {
	if len(ids) == 0 {
		return
	}
	ui.Text(c, label+"："+strings.Join(ids, "、")).FontSize(12).TextColor(c.Theme().TextMuted)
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
