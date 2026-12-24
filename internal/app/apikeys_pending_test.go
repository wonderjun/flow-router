package app

import (
	"context"
	"errors"
	"testing"

	"github.com/egoist/mygo/ui"

	"flow-router/internal/domain/apikey"
	"flow-router/internal/ports"
)

type b4JobQueue struct{ jobs []func() }

func (q *b4JobQueue) async(fn func()) { q.jobs = append(q.jobs, fn) }

func (q *b4JobQueue) runNext(t *testing.T) {
	t.Helper()
	if len(q.jobs) == 0 {
		t.Fatal("no queued background job")
	}
	job := q.jobs[0]
	q.jobs = q.jobs[1:]
	job()
}

func b4TypeInto(t *testing.T, tt *ui.Tester, label, text string) {
	t.Helper()
	field, ok := tt.AccessByRole(ui.RoleTextField, label)
	if !ok {
		t.Fatalf("field %q missing: %q", label, tt.Texts())
	}
	tt.ClickAt(field.Bounds.X+field.Bounds.W/2, field.Bounds.Y+field.Bounds.H/2)
	tt.Type(text)
	tt.Frame()
}

func b4DismissPendingDialog(t *testing.T, h *harness) {
	t.Helper()
	h.tt.Key(0, ui.KeyEscape)
	h.tt.Frame()
	var dialog ui.AccessInfo
	found := false
	for _, info := range h.tt.AccessAll() {
		if info.Role == ui.RoleDialog {
			dialog, found = info, true
			break
		}
	}
	if !found || dialog.Bounds.W <= 0 || dialog.Bounds.H <= 0 {
		t.Fatalf("pending dialog disappeared after Escape: %q", h.tt.Texts())
	}
	h.tt.ClickAt(2, 2)
	h.tt.Frame()
}

func TestB4CreatePendingDialogSurvivesDismissalAndShowsSecretOnce(t *testing.T) {
	h := newHarness(t)
	startB4App(t, h, nil)
	creates := 0
	const secret = "fk-DEMO-ONLY-NOT-A-REAL-KEY"
	h.gw.CreateKeyFunc = func(context.Context, apikey.CreateInput) (apikey.Key, string, error) {
		creates++
		return b4AppKey(), secret, nil
	}
	var jobs b4JobQueue
	h.a.async = jobs.async

	if err := h.tt.Click("创建密钥"); err != nil {
		t.Fatal(err)
	}
	h.tt.Frame()
	b4TypeInto(t, h.tt, "名称", "pending-create")
	if err := h.tt.Click("优选线路"); err != nil {
		t.Fatal(err)
	}
	h.tt.Frame()
	if err := h.tt.Click("创建"); err != nil {
		t.Fatal(err)
	}
	h.tt.Frame()
	if creates != 0 || len(jobs.jobs) != 1 || h.a.apiKeyPage.busy != "create" {
		t.Fatalf("submit did not enter one pending create: calls=%d jobs=%d busy=%q", creates, len(jobs.jobs), h.a.apiKeyPage.busy)
	}
	for _, label := range []string{"取消", "保存中…"} {
		button, ok := h.tt.AccessByRole(ui.RoleButton, label)
		if !ok || !button.Disabled {
			t.Fatalf("pending action %q not disabled: %+v", label, button)
		}
	}
	b4DismissPendingDialog(t, h)
	if !h.a.apiKeyPage.view.Create.Open || !h.tt.HasText("创建 API Key") {
		t.Fatalf("pending create was dismissed: %q", h.tt.Texts())
	}
	_ = h.tt.Click("取消")
	h.a.closeCreateAPIKey()
	h.a.submitCreateAPIKey()
	if len(jobs.jobs) != 1 || !h.a.apiKeyPage.view.Create.Open {
		t.Fatal("disabled cancel or repeated submit changed the pending create")
	}

	jobs.runNext(t)
	h.disp.RunAll()
	h.tt.Frame()
	if creates != 1 || h.a.apiKeyPage.plaintext != secret || !b4SecretVisible(h) {
		t.Fatalf("create completion lost or duplicated: calls=%d plaintext=%q texts=%q", creates, h.a.apiKeyPage.plaintext, h.tt.Texts())
	}
}

func TestB4EditPendingDialogSurvivesDismissalAndFailureRemainsRetryable(t *testing.T) {
	h := newHarness(t)
	startB4App(t, h, []apikey.Key{b4AppKey()})
	updates := 0
	h.gw.UpdateKeyFunc = func(context.Context, string, apikey.UpdateInput) error {
		updates++
		return ports.NewBusinessError(5002, "合成编辑失败", "")
	}
	var jobs b4JobQueue
	h.a.async = jobs.async

	if err := h.tt.Click("编辑"); err != nil {
		t.Fatal(err)
	}
	h.tt.Frame()
	b4TypeInto(t, h.tt, "描述", "-pending")
	if err := h.tt.Click("保存"); err != nil {
		t.Fatal(err)
	}
	h.tt.Frame()
	if updates != 0 || len(jobs.jobs) != 1 || h.a.apiKeyPage.busy != "update" {
		t.Fatalf("submit did not enter one pending update: calls=%d jobs=%d busy=%q", updates, len(jobs.jobs), h.a.apiKeyPage.busy)
	}
	b4DismissPendingDialog(t, h)
	h.a.closeEditAPIKey()
	h.a.cancelClearAPIKeyGroups()
	h.a.submitEditAPIKey()
	if !h.a.apiKeyPage.view.Edit.Open || len(jobs.jobs) != 1 {
		t.Fatal("pending edit was canceled or submitted twice")
	}

	jobs.runNext(t)
	h.disp.RunAll()
	h.tt.Frame()
	if updates != 1 || !h.a.apiKeyPage.view.Edit.Open || !h.tt.HasText("合成编辑失败") {
		t.Fatalf("edit failure not visible and retryable: calls=%d texts=%q", updates, h.tt.Texts())
	}
	button, ok := h.tt.AccessByRole(ui.RoleButton, "保存")
	if !ok || button.Disabled {
		t.Fatalf("failed edit did not re-enable save: %+v", button)
	}
	if len(jobs.jobs) != 0 {
		t.Fatal("failed edit auto-retried")
	}
	_ = h.tt.Click("保存")
	if len(jobs.jobs) != 1 {
		t.Fatal("explicit retry did not queue exactly one update")
	}
}

func TestB4DangerConfirmationPendingDismissalAndDuplicateConfirm(t *testing.T) {
	for _, tc := range []struct {
		name      string
		action    string
		confirm   string
		kind      string
		failFirst bool
	}{
		{name: "revoke", action: "撤销", confirm: "确认撤销", kind: "revoke"},
		{name: "delete", action: "删除", confirm: "确认删除", kind: "delete", failFirst: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t)
			startB4App(t, h, []apikey.Key{b4AppKey()})
			calls := 0
			if tc.kind == "revoke" {
				h.gw.RevokeKeyFunc = func(context.Context, string) error { calls++; return nil }
			} else {
				h.gw.DeleteKeyFunc = func(context.Context, string) error {
					calls++
					if calls == 1 {
						return errors.New("合成删除失败")
					}
					return nil
				}
			}
			var jobs b4JobQueue
			h.a.async = jobs.async

			if err := h.tt.Click(tc.action); err != nil {
				t.Fatal(err)
			}
			h.tt.Frame()
			h.tt.Key(0, ui.KeyEscape)
			h.tt.Frame()
			if h.a.apiKeyPage.view.Confirm.Open {
				t.Fatal("idle danger confirmation did not cancel on Escape")
			}
			if err := h.tt.Click(tc.action); err != nil {
				t.Fatal(err)
			}
			h.tt.Frame()
			if tc.kind == "revoke" {
				h.tt.Key(0, ui.KeyEnter)
			} else if err := h.tt.Click(tc.confirm); err != nil {
				t.Fatal(err)
			}
			h.tt.Frame()
			if calls != 0 || len(jobs.jobs) != 1 || string(h.a.apiKeyPage.busy) != tc.kind {
				t.Fatalf("danger confirmation did not queue once: calls=%d jobs=%d busy=%q", calls, len(jobs.jobs), h.a.apiKeyPage.busy)
			}
			b4DismissPendingDialog(t, h)
			for _, label := range []string{"取消", "处理中…"} {
				button, ok := h.tt.AccessByRole(ui.RoleButton, label)
				if !ok || !button.Disabled {
					t.Fatalf("pending confirmation action %q not disabled: %+v", label, button)
				}
			}
			h.a.cancelAPIKeyConfirm()
			h.a.confirmAPIKeyAction()
			if !h.a.apiKeyPage.view.Confirm.Open || len(jobs.jobs) != 1 {
				t.Fatal("pending danger confirmation was canceled or duplicated")
			}

			jobs.runNext(t)
			h.disp.RunAll()
			h.tt.Frame()
			if tc.failFirst {
				if calls != 1 || !h.a.apiKeyPage.view.Confirm.Open || !h.tt.HasText("合成删除失败") {
					t.Fatalf("delete failure not retained: calls=%d texts=%q", calls, h.tt.Texts())
				}
				retry, ok := h.tt.AccessByRole(ui.RoleButton, "重试")
				if !ok || retry.Disabled {
					t.Fatalf("delete retry unavailable: %+v", retry)
				}
				_ = h.tt.Click("重试")
				jobs.runNext(t)
				h.disp.RunAll()
				h.tt.Frame()
			}
			wantCalls := 1
			if tc.failFirst {
				wantCalls = 2
			}
			if calls != wantCalls {
				t.Fatalf("danger action call count = %d, want %d", calls, wantCalls)
			}
			if h.a.apiKeyPage.view.Confirm.Open || h.a.apiKeyPage.plaintext != "" {
				t.Fatalf("successful danger action left transient state: %+v", h.a.apiKeyPage.view)
			}
		})
	}
}
