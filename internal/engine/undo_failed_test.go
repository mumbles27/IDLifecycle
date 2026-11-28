package engine

import (
	"errors"
	"strings"
	"testing"

	"idlifecycle/internal/cloud"
	"idlifecycle/internal/model"
	"idlifecycle/internal/store"
)

// partlyFailedCloud gives E1 a cloud_groups change that adds All Staff (done) and Sales Team (refused: it
// became role-assignable), so it fails with one membership live.
func (e *env) partlyFailedCloud() (model.Change, *cloud.Fake) {
	e.t.Helper()
	f := e.withCloud()
	e.tweak(func(s *model.Settings) { s.Lifecycle.ActiveAdd = []string{ref(cgAll)} })
	e.grantRole("r-mkt", ref(cgSales))
	e.provision()
	e.entraSync(f)
	e.run()
	var jane model.Change
	for _, c := range e.changes(model.StatusPending, model.ChangeCloudGroups) {
		if c.ExternalID == "E1" {
			jane = c
		}
	}
	_, err := e.eng.Approve(e.ctx, jane.ID, "alice", "ok")
	e.must(err)
	f.Groups[cgSales].RoleAssignable = true // became role-assignable since the plan: the script refuses it
	_, err = e.eng.Execute(e.ctx)
	e.must(err)
	got, err := e.st.GetChange(e.ctx, jane.ID)
	e.must(err)
	eq(e.t, "failed", got.Status, model.StatusFailed)
	eq(e.t, "the added group is live", cloudMembers(f, "user-e1"), "All Staff")
	return got, f
}

func (e *env) requestUndo(changeID string) (model.Change, UndoPreview) {
	e.t.Helper()
	pv := e.previewUndo(changeID)
	u, err := e.eng.RequestUndo(e.ctx, changeID, "alice", UndoRequest{Reason: "rolled back in a test", Confirm: pv.ConfirmText, PreviewHash: pv.Hash})
	e.must(err)
	return u, pv
}

func TestUndoOfAPartlyFailedChangeCoversWhatWasWritten(t *testing.T) {
	e := newEnv(t)
	c, f := e.partlyFailedCloud()
	if c.AppliedState == nil || strings.Join(c.AppliedState.Before.CloudAdded, ",") != cgAll {
		t.Fatalf("the written part is recorded: %+v", c.AppliedState)
	}
	if _, err := e.eng.Reject(e.ctx, c.ID, "alice", "not wanted after all"); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("a change with a live part is not rejected: %v", err)
	}

	pv := e.previewUndo(c.ID)
	eq(t, "only the written group is undone", strings.Join(pv.Payload.CloudRemove, ","), cgAll)
	eq(t, "nothing added back", len(pv.Payload.CloudAdd), 0)
	if _, err := e.eng.RequestUndo(e.ctx, c.ID, "alice", UndoRequest{Reason: "rolled back in a test", Confirm: "nope", PreviewHash: pv.Hash}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("the typed confirmation is still needed: %v", err)
	}
	u, err := e.eng.RequestUndo(e.ctx, c.ID, "alice", UndoRequest{Reason: "rolled back in a test", Confirm: pv.ConfirmText, PreviewHash: pv.Hash})
	e.must(err)

	// Retry and undo never both run: while the undo waits, the failed change is not retried.
	if _, err := e.eng.Retry(e.ctx, c.ID, "alice", "", ""); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("retry while an undo waits: %v", err)
	}
	_, err = e.eng.ApproveUndo(e.ctx, u.ID, "bob", "ok", pv.ConfirmText)
	e.must(err)
	_, err = e.eng.Execute(e.ctx)
	e.must(err)
	got, err := e.st.GetChange(e.ctx, u.ID)
	e.must(err)
	eq(t, "undo applied", got.Status, model.StatusApplied)
	eq(t, "the written part is gone", cloudMembers(f, "user-e1"), "")

	// Undone: still no retry, and the next sync proposes the plan afresh instead of keeping the failed change.
	if _, err := e.eng.Retry(e.ctx, c.ID, "alice", "", ""); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("retry after the undo: %v", err)
	}
	f.Groups[cgSales].RoleAssignable = false // the same plan as the failed change
	run := e.run()
	eq(t, "planned again", run.Counters["planned_cloud_groups"], 1)
}

func TestRetryOfAFailedUndoNeedsWhatApprovingIt(t *testing.T) {
	e := newEnv(t)
	e.tweak(func(s *model.Settings) { s.Undo.SecondPerson = true })
	c, f := e.partlyFailedCloud()
	u, pv := e.requestUndo(c.ID)
	_, err := e.eng.ApproveUndo(e.ctx, u.ID, "bob", "ok", pv.ConfirmText)
	e.must(err)
	f.Err = errors.New("graph is down")
	_, err = e.eng.Execute(e.ctx)
	e.must(err)
	got, _ := e.st.GetChange(e.ctx, u.ID)
	eq(t, "undo failed", got.Status, model.StatusFailed)
	f.Err = nil

	// The failed undo keeps the original from being retried.
	if _, err := e.eng.Retry(e.ctx, c.ID, "bob", "", ""); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("retry of the change while its undo failed: %v", err)
	}
	if _, err := e.eng.Retry(e.ctx, u.ID, "bob", "", ""); !errors.Is(err, ErrInvalid) {
		t.Fatalf("retrying an undo needs the typed confirmation: %v", err)
	}
	if _, err := e.eng.Retry(e.ctx, u.ID, "alice", "", pv.ConfirmText); !errors.Is(err, ErrForbidden) {
		t.Fatalf("undo.second_person applies to a retry too: %v", err)
	}
	got, err = e.eng.Retry(e.ctx, u.ID, "bob", "graph is back", strings.ToUpper(pv.ConfirmText))
	e.must(err)
	eq(t, "queued again", got.Status, model.StatusApproved)
	_, err = e.eng.Execute(e.ctx)
	e.must(err)
	eq(t, "the undo ran", cloudMembers(f, "user-e1"), "")
}

// A retry that runs and fails again while an undo request's dry run runs leaves the status "failed" as before; the
// request must still see that the change moved on.
func TestUndoRequestSeesARetryDuringItsPreview(t *testing.T) {
	e := newEnv(t)
	c, _ := e.partlyFailedCloud()
	pv := e.previewUndo(c.ID)
	_, err := e.eng.Retry(e.ctx, c.ID, "alice", "", "")
	e.must(err)
	_, err = e.eng.Execute(e.ctx)
	e.must(err)
	again, _ := e.st.GetChange(e.ctx, c.ID)
	eq(t, "failed again", again.Status, model.StatusFailed)
	if _, err := e.eng.queueUndo(e.ctx, pv, "alice", "rolled back in a test", false, nil, ""); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("an undo built from the earlier preview: %v", err)
	}
}

func TestRejectOfAFailedChangeOnlyWhenNothingWasWritten(t *testing.T) {
	e := newEnv(t)
	e.writeCSV(row("E1", "Jane", "Doe", "Marketing", "Designer", "A", ""))
	e.run()
	e.fake.FailExternal["E1"] = "insufficient access rights"
	e.approveAll(model.ChangeCreate)
	cr := e.changes(model.StatusFailed, model.ChangeCreate)[0]
	if _, err := e.eng.Reject(e.ctx, cr.ID, "alice", "not wanted after all"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("a failed create may have done part of its work: %v", err)
	}

	// An update whose script reported the item failed with nothing written: rejectable.
	delete(e.fake.FailExternal, "E1")
	_, err := e.eng.Retry(e.ctx, cr.ID, "alice", "", "")
	e.must(err)
	_, err = e.eng.Execute(e.ctx)
	e.must(err)
	e.writeCSV(row("E1", "Jane", "Doe", "Marketing", "Lead", "A", ""))
	e.run()
	e.fake.FailExternal["E1"] = "insufficient access rights"
	e.approveAll(model.ChangeUpdate)
	up := e.changes(model.StatusFailed, model.ChangeUpdate)[0]
	if pv, err := e.eng.PreviewUndo(e.ctx, up.ID); err != nil || pv.Undoable {
		t.Fatalf("nothing to undo: %+v %v", pv.UndoPlan.Reason, err)
	}

	// The same update failing as a whole call (no result of its own): it may have written something.
	delete(e.fake.FailExternal, "E1")
	e.fake.ActionErr = errors.New("script timed out")
	_, err = e.eng.Retry(e.ctx, up.ID, "alice", "", "")
	e.must(err)
	_, err = e.eng.Execute(e.ctx)
	e.must(err)
	if _, err := e.eng.Reject(e.ctx, up.ID, "alice", "not wanted after all"); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("reject after an attempt without a result: %v", err)
	}
	if pv, err := e.eng.PreviewUndo(e.ctx, up.ID); err != nil || pv.Undoable || !strings.Contains(pv.Reason, "without a result") {
		t.Fatalf("undo after an attempt without a result: %q %v", pv.Reason, err)
	}

	// Once an attempt reports again, a failure that wrote nothing can be rejected.
	e.fake.ActionErr = nil
	e.fake.FailExternal["E1"] = "insufficient access rights"
	_, err = e.eng.Retry(e.ctx, up.ID, "alice", "", "")
	e.must(err)
	_, err = e.eng.Execute(e.ctx)
	e.must(err)
	got, err := e.eng.Reject(e.ctx, up.ID, "alice", "not wanted after all")
	e.must(err)
	eq(t, "rejected", got.Status, model.StatusRejected)
}

func TestPasswordTemplateErrorNeverQuotesTheTemplate(t *testing.T) {
	e := newEnv(t)
	e.tweak(func(s *model.Settings) {
		s.NewUser.PasswordMode = model.PasswordModeTemplate
		s.NewUser.PasswordTemplate = `Xy7!{{ slice .FirstName 0 50 }}`
	})
	e.writeCSV(row("E1", "Jane", "Doe", "Marketing", "Designer", "A", ""))
	e.run()
	e.approveAll(model.ChangeCreate)
	failed := e.changes(model.StatusFailed, model.ChangeCreate)
	if len(failed) != 1 {
		t.Fatalf("the create fails on the template: %+v", e.changes("", model.ChangeCreate))
	}
	msg := failed[0].Error
	for _, bad := range []string{"slice", "FirstName", "Xy7", "{{"} {
		if strings.Contains(msg, bad) {
			t.Errorf("the change error quotes the template (%q): %s", bad, msg)
		}
	}
	if !strings.Contains(msg, "password_template could not be rendered") {
		t.Errorf("the error still says what failed: %s", msg)
	}
}
