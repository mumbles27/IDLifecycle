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
