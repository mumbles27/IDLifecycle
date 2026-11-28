package store

import (
	"context"
	"errors"
	"testing"
	"time"

	"idlifecycle/internal/model"
)

func testUndoHolds(t *testing.T, s *Store) {
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	orig := model.Change{ID: "undo-orig", RunID: "r", IdentityID: "i1", ExternalID: "E1", Type: model.ChangeUpdate, Status: model.StatusApplied, CreatedAt: now}
	if err := s.InsertChange(ctx, orig); err != nil {
		t.Fatal(err)
	}
	title := "Analyst"
	st := model.AppliedState{Before: model.BeforeState{DN: "CN=a,OU=x", Attributes: map[string]*string{"title": &title, "pager": nil}}, Sam: "jdoe", At: now}
	if err := s.SetChangeAppliedState(ctx, orig.ID, st); err != nil {
		t.Fatal(err)
	}
	got, err := s.GetChange(ctx, orig.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.AppliedState == nil || got.AppliedState.Sam != "jdoe" || *got.AppliedState.Before.Attributes["title"] != "Analyst" {
		t.Fatalf("applied state not read back: %+v", got.AppliedState)
	}
	if v, ok := got.AppliedState.Before.Attributes["pager"]; !ok || v != nil {
		t.Fatalf("an empty attribute must come back as null: %+v", got.AppliedState.Before.Attributes)
	}

	undo := model.Change{ID: "undo-1", RunID: "", IdentityID: "i1", ExternalID: "E1", Type: model.ChangeUndo, Status: model.StatusPending, CreatedAt: now,
		Payload: model.ChangePayload{Undo: &model.UndoPayload{Of: orig.ID, OfType: model.ChangeUpdate, Script: model.UndoScriptSet}}}
	if err := s.InsertChange(ctx, undo); err != nil {
		t.Fatal(err)
	}
	got, _ = s.GetChange(ctx, orig.ID)
	if got.UndoPending != undo.ID {
		t.Fatalf("pending undo not reported: %q", got.UndoPending)
	}
	u, _ := s.GetChange(ctx, undo.ID)
	if u.UndoOf != orig.ID {
		t.Fatalf("undo_of not set: %q", u.UndoOf)
	}
	if err := s.SetChangeUndoneBy(ctx, orig.ID, undo.ID); err != nil {
		t.Fatal(err)
	}
	list, _, err := s.ListChanges(ctx, ChangeFilter{IdentityID: "i1", Status: model.StatusApplied}, Page{Limit: 10})
	if err != nil || len(list) != 1 || list[0].UndoneBy != undo.ID || list[0].AppliedState == nil {
		t.Fatalf("list: %v %+v", err, list)
	}

	later := now.Add(time.Hour)
	past := now.Add(-time.Hour)
	for _, h := range []model.Hold{
		{ID: "h1", IdentityID: "i1", Kind: model.HoldAttribute, Key: "title", Reason: "wrong title", CreatedBy: "alice", CreatedAt: now, ChangeID: undo.ID},
		{ID: "h2", IdentityID: "i1", Kind: model.HoldState, Until: &later, CreatedBy: "alice", CreatedAt: now.Add(time.Second)},
		{ID: "h3", IdentityID: "i2", Kind: model.HoldOU, Until: &past, CreatedBy: "alice", CreatedAt: now},
	} {
		if err := s.InsertHold(ctx, h); err != nil {
			t.Fatal(err)
		}
	}
	hs, err := s.ListHolds(ctx, "i1")
	if err != nil || len(hs) != 2 || hs[0].Key != "title" || hs[0].Until != nil || hs[1].Until == nil || !hs[1].Until.Equal(later) {
		t.Fatalf("list holds: %v %+v", err, hs)
	}
	active, err := s.ActiveHolds(ctx, now)
	if err != nil || len(active["i1"]) != 2 || len(active["i2"]) != 0 {
		t.Fatalf("active holds (the expired one must be left out): %v %+v", err, active)
	}
	if _, err := s.DeleteHold(ctx, "i2", "h1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a hold of another identity must not be released: %v", err)
	}
	h, err := s.DeleteHold(ctx, "i1", "h1")
	if err != nil || h.Reason != "wrong title" {
		t.Fatalf("release: %v %+v", err, h)
	}
	if hs, _ := s.ListHolds(ctx, "i1"); len(hs) != 1 {
		t.Fatalf("hold not released: %+v", hs)
	}
}

// The status and the state a change found are written together, or not at all.
func testFinishChangeState(t *testing.T, s *Store) {
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	title := "Analyst"
	st := &model.AppliedState{Before: model.BeforeState{Attributes: map[string]*string{"title": &title}}, Attempt: 1, At: now}
	for _, c := range []model.Change{
		{ID: "fin-applying", IdentityID: "i1", ExternalID: "E1", Type: model.ChangeUpdate, Status: model.StatusApplying, CreatedAt: now},
		{ID: "fin-pending", IdentityID: "i1", ExternalID: "E1", Type: model.ChangeUpdate, Status: model.StatusPending, CreatedAt: now},
	} {
		if err := s.InsertChange(ctx, c); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.FinishChangeState(ctx, "fin-applying", model.StatusFailed, "boom", st); err != nil {
		t.Fatal(err)
	}
	got, err := s.GetChange(ctx, "fin-applying")
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != model.StatusFailed || got.Error != "boom" || got.AppliedState == nil || got.AppliedState.Attempt != 1 ||
		*got.AppliedState.Before.Attributes["title"] != "Analyst" {
		t.Fatalf("status and state together: %+v %+v", got, got.AppliedState)
	}
	// A change that is not applying any more: neither the status nor the state is written.
	if err := s.FinishChangeState(ctx, "fin-pending", model.StatusFailed, "boom", st); !errors.Is(err, ErrConflict) {
		t.Fatalf("finish a change that is not applying: %v", err)
	}
	var n int
	if err := s.queryRow(ctx, `SELECT COUNT(*) FROM change_undo WHERE change_id = ?`, "fin-pending").Scan(&n); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.GetChange(ctx, "fin-pending"); n != 0 || got.Status != model.StatusPending {
		t.Fatalf("the refused finish wrote something: %d state row(s), status %s", n, got.Status)
	}
}
