package engine

import (
	"errors"
	"strings"
	"testing"
	"time"

	"idlifecycle/internal/model"
)

func (e *env) pin(ext, kind, key string) model.Hold {
	e.t.Helper()
	h, err := e.eng.PinManual(e.ctx, e.identity(ext).ID, "carol", PinRequest{Kind: kind, Key: key, Reason: "kept as it is by hand"})
	e.must(err)
	return h
}

func TestDisableAndEnableKeepHeldGroupsAndOU(t *testing.T) {
	e := newEnv(t)
	e.tweak(func(s *model.Settings) { s.Lifecycle.DisabledRemove = model.DisabledRemoveAllExcept })
	e.provision()
	e.pin("E1", model.HoldGroup, gMkt)
	e.pin("E1", model.HoldOU, "")

	// Leaver with a held group and a held OU: disabled, but stays in the group and where she is.
	e.writeCSV(row("E1", "Jane", "Doe", "Marketing", "Designer", "T", ""), row("E2", "Bob", "Smith", "Engineering", "Developer", "T", ""))
	e.run()
	var jane model.Change
	for _, c := range e.changes(model.StatusPending, model.ChangeDisable) {
		if c.ExternalID == "E1" {
			jane = c
		}
	}
	eq(t, "only the unheld group is removed", strings.Join(jane.Payload.RemoveGroups, "|"), gAll)
	eq(t, "no move", jane.Payload.MoveTo, "")
	eq(t, "disables approved", e.approveAll(model.ChangeDisable), 2)
	u := e.user("E1")
	eq(t, "disabled", u.Enabled, false)
	eq(t, "held group kept", hasGroup(u, gMkt), true)
	eq(t, "not moved", u.DN, "CN=Jane Doe,"+baseOU)
	eq(t, "Bob moved as usual", e.user("E2").DN, "CN=Bob Smith,"+disabledOU)

	// Rehire with a held OU and group: enabled, but not moved back and not put back into the held group.
	e.pin("E2", model.HoldGroup, gAll)
	e.pin("E2", model.HoldOU, "")
	e.writeCSV(row("E1", "Jane", "Doe", "Marketing", "Designer", "T", ""), row("E2", "Bob", "Smith", "Engineering", "Developer", "A", ""))
	e.run()
	en := e.onePending(model.ChangeEnable)
	eq(t, "no move out of the disabled OU", en.Payload.MoveTo, "")
	eq(t, "held group not added", len(en.Payload.AddGroups), 0)
	e.approveAll(model.ChangeEnable)
	b := e.user("E2")
	eq(t, "enabled", b.Enabled, true)
	eq(t, "still in the disabled OU", b.DN, "CN=Bob Smith,"+disabledOU)
	eq(t, "not in the held group", hasGroup(b, gAll), false)
}

func TestExecutorRechecksHoldsBeforeApplying(t *testing.T) {
	e := newEnv(t)
	n := &recordingNotifier{}
	e.eng.Notifier = n
	e.provision()
	e.writeCSV(row("E1", "Jane", "Doe", "Marketing", "Lead", "A", ""), row("E2", "Bob", "Smith", "Engineering", "Developer", "T", ""))
	e.run()
	up, dis := e.onePending(model.ChangeUpdate), e.onePending(model.ChangeDisable)
	for _, c := range []model.Change{up, dis} {
		_, err := e.eng.Approve(e.ctx, c.ID, "alice", "ok")
		e.must(err)
	}
	// Pinned after the approval, before the executor ran.
	e.pin("E1", model.HoldAttribute, "title")
	e.pin("E2", model.HoldState, "")
	_, err := e.eng.Execute(e.ctx)
	e.must(err)

	for _, tc := range []struct {
		c    model.Change
		hold string
	}{{up, "attribute title"}, {dis, "account state"}} {
		got, err := e.st.GetChange(e.ctx, tc.c.ID)
		e.must(err)
		eq(t, tc.c.Type+" failed", got.Status, model.StatusFailed)
		if !strings.Contains(got.Error, "Manual hold on "+tc.hold) || !strings.Contains(got.Error, "carol") {
			t.Errorf("the error names the hold: %q", got.Error)
		}
	}
	eq(t, "title untouched", e.user("E1").Attrs["title"], "Designer")
	eq(t, "Bob still enabled", e.user("E2").Enabled, true)
	if len(n.events(model.EventChangesFailed)) != 1 {
		t.Errorf("the held changes are reported: %+v", n.sent)
	}

	// Retrying while the hold is there fails again; once it is released the change applies.
	_, err = e.eng.Retry(e.ctx, up.ID, "alice", "", "")
	e.must(err)
	_, err = e.eng.Execute(e.ctx)
	e.must(err)
	got, _ := e.st.GetChange(e.ctx, up.ID)
	eq(t, "still held", got.Status, model.StatusFailed)
	holds, _ := e.st.ListHolds(e.ctx, e.identity("E1").ID)
	_, err = e.eng.ReleaseHold(e.ctx, e.identity("E1").ID, holds[0].ID, "carol")
	e.must(err)
	_, err = e.eng.Retry(e.ctx, up.ID, "alice", "", "")
	e.must(err)
	_, err = e.eng.Execute(e.ctx)
	e.must(err)
	eq(t, "applied once released", e.user("E1").Attrs["title"], "Lead")

	// A failed disable is never rejected: only update and cloud changes record what a failed attempt wrote.
	if _, err := e.eng.Reject(e.ctx, dis.ID, "alice", "Bob stays, HR is wrong"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("reject of a failed disable: %v", err)
	}
}

// A leaver with a cloud_group hold on a group they are no longer in (an undone add) still loses every other
// membership: the planner keeps the held group, and the executor accepts the plan.
func TestRemoveAllKeepsHeldCloudGroupsTheUserIsNotIn(t *testing.T) {
	e := newEnv(t)
	f := e.withCloud()
	e.grantRole("r-mkt", ref(cgSales))
	e.tweak(func(s *model.Settings) {
		s.Lifecycle = model.LifecycleGroups{ActiveAdd: []string{ref(cgAll)}, DisabledRemove: model.DisabledRemoveAllExcept}
	})
	e.provision()
	e.entraSync(f)
	e.run()
	var jane model.Change
	for _, c := range e.changes(model.StatusPending, model.ChangeCloudGroups) {
		if c.ExternalID == "E1" {
			jane = c
		}
	}
	e.approveAll(model.ChangeCloudGroups)
	eq(t, "in both", cloudMembers(f, "user-e1"), "All Staff,Sales Team")
	e.undoItems(jane.ID, []string{itemCloudAdd + cgSales}, true) // the default hold: don't add or remove Sales Team
	eq(t, "out of Sales Team", cloudMembers(f, "user-e1"), "All Staff")

	e.writeCSV(row("E1", "Jane", "Doe", "Marketing", "Designer", "T", ""), row("E2", "Bob", "Smith", "Engineering", "Developer", "A", ""))
	e.run()
	c := e.oneCloud(model.StatusPending)
	if !c.Payload.CloudRemoveAll || !strings.Contains(strings.Join(c.Payload.CloudKeep, ","), cgSales) {
		t.Fatalf("the held group is on the keep list: %+v", c.Payload)
	}
	e.approveAll(model.ChangeCloudGroups)
	got, err := e.st.GetChange(e.ctx, c.ID)
	e.must(err)
	eq(t, "applied, not refused by the hold check", got.Status, model.StatusApplied)
	eq(t, "every other membership removed", cloudMembers(f, "user-e1"), "")
}

// A create for a person with attribute and group holds (from an earlier account) leaves those out, so the executor
// does not refuse it.
func TestCreateLeavesHeldAttributesAndGroupsOut(t *testing.T) {
	e := newEnv(t)
	e.writeCSV(row("E1", "Jane", "Doe", "Marketing", "Designer", "A", ""))
	e.run()
	e.pin("E1", model.HoldAttribute, "title")
	e.pin("E1", model.HoldGroup, gMkt)
	e.run()
	c := e.onePending(model.ChangeCreate)
	if _, ok := c.Payload.Attributes["title"]; ok || strings.Contains(strings.Join(c.Payload.Groups, "|"), gMkt) {
		t.Fatalf("held items left out of the create: %+v", c.Payload)
	}
	eq(t, "created", e.approveAll(model.ChangeCreate), 1)
	u := e.user("E1")
	eq(t, "no title", u.Attrs["title"], "")
	eq(t, "not in the held group", hasGroup(u, gMkt), false)
	eq(t, "other groups as usual", hasGroup(u, gAll), true)
}

func TestHeldChange(t *testing.T) {
	now := time.Date(2026, 3, 1, 9, 0, 0, 0, time.UTC)
	past := now.Add(-time.Hour)
	update := model.Change{Type: model.ChangeUpdate, Payload: model.ChangePayload{
		Set: map[string]model.AttrDiff{"title": {To: "x"}}, Clear: []string{"mobile"}, AddGroups: []string{gAll}, MoveTo: baseOU}}
	cloudAll := model.Change{Type: model.ChangeCloudGroups, Payload: model.ChangePayload{CloudRemoveAll: true, CloudKeep: []string{cgKeep}}}
	for _, tc := range []struct {
		name string
		c    model.Change
		h    model.Hold
		held bool
	}{
		{"all holds everything", update, model.Hold{Kind: model.HoldAll}, true},
		{"state does not hold an update", update, model.Hold{Kind: model.HoldState}, false},
		{"state holds a disable", model.Change{Type: model.ChangeDisable}, model.Hold{Kind: model.HoldState}, true},
		{"attribute set", update, model.Hold{Kind: model.HoldAttribute, Key: "Title"}, true},
		{"attribute cleared", update, model.Hold{Kind: model.HoldAttribute, Key: "mobile"}, true},
		{"other attribute", update, model.Hold{Kind: model.HoldAttribute, Key: "sn"}, false},
		{"group", update, model.Hold{Kind: model.HoldGroup, Key: strings.ToLower(gAll)}, true},
		{"other group", update, model.Hold{Kind: model.HoldGroup, Key: gMkt}, false},
		{"ou with a move", update, model.Hold{Kind: model.HoldOU}, true},
		{"ou without a move", model.Change{Type: model.ChangeUpdate}, model.Hold{Kind: model.HoldOU}, false},
		{"remove all takes the held cloud group", cloudAll, model.Hold{Kind: model.HoldCloudGroup, Key: cgOther}, true},
		{"remove all keeps it", cloudAll, model.Hold{Kind: model.HoldCloudGroup, Key: cgKeep}, false},
		{"expired", update, model.Hold{Kind: model.HoldAll, Until: &past}, false},
		{"undo is exempt", model.Change{Type: model.ChangeUndo}, model.Hold{Kind: model.HoldAll}, false},
	} {
		if got := heldChange(tc.c, []model.Hold{tc.h}, now) != nil; got != tc.held {
			t.Errorf("%s: held %v, want %v", tc.name, got, tc.held)
		}
	}
}
