package engine

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"math/big"
	"strings"
	"time"

	"idlifecycle/internal/ad"
	"idlifecycle/internal/cloud"
	"idlifecycle/internal/model"
	"idlifecycle/internal/store"
)

// ---- approvals -----------------------------------------------------------------

// Approve moves a pending change to approved and wakes the executor.
func (e *Engine) Approve(ctx context.Context, id, by, note string) (model.Change, error) {
	if c, err := e.Store.GetChange(ctx, id); err == nil {
		switch {
		case c.Payload.NeedsOU:
			return c, fmt.Errorf("%w: choose an OU for this change first (%s)", ErrInvalid, c.Payload.OUReason)
		case c.Payload.NeedsName:
			return c, fmt.Errorf("%w: choose a username for this change first (%s)", ErrInvalid, conflictText(c.Payload.NameConflicts))
		case c.Type == model.ChangeLink && (c.Payload.Link == nil || c.Payload.Link.Chosen == ""):
			return c, fmt.Errorf("%w: choose the matching account first, or create a new account instead", ErrInvalid)
		case c.Type == model.ChangeUndo:
			return c, fmt.Errorf("%w: undo changes are approved one at a time, with the typed confirmation", ErrInvalid)
		}
	}
	return e.decide(ctx, id, model.StatusPending, model.StatusApproved, by, note, "change.approve")
}

// ApproveUndo approves an undo change. confirm must be the account name the request showed (typed by the approver);
// with undo.second_person the approver must not be the person who requested it. Other changes go to Approve.
func (e *Engine) ApproveUndo(ctx context.Context, id, by, note, confirm string) (model.Change, error) {
	c, err := e.Store.GetChange(ctx, id)
	if err != nil {
		return c, err
	}
	if c.Type != model.ChangeUndo || c.Payload.Undo == nil {
		return e.Approve(ctx, id, by, note)
	}
	if err := e.checkUndoDecision(ctx, c, by, confirm, "approve"); err != nil {
		return c, err
	}
	return e.decide(ctx, id, model.StatusPending, model.StatusApproved, by, note, "change.approve")
}

// checkUndoDecision applies the rules for letting undo change c run (approve, or retry after it failed): undo is on,
// confirm is the account name the request showed, and with undo.second_person by is not the requester.
func (e *Engine) checkUndoDecision(ctx context.Context, c model.Change, by, confirm, verb string) error {
	s, err := e.Store.GetSettings(ctx)
	if err != nil {
		return err
	}
	u := c.Payload.Undo
	switch {
	case !s.Undo.Enabled:
		return fmt.Errorf("%w: undo is turned off in Settings", ErrInvalid)
	case !strings.EqualFold(strings.TrimSpace(confirm), u.ConfirmText):
		return fmt.Errorf("%w: type %s to confirm this undo", ErrInvalid, u.ConfirmText)
	case s.Undo.SecondPerson && strings.EqualFold(by, u.RequestedBy):
		return fmt.Errorf("%w: undo.second_person is on: someone other than %s must %s this undo", ErrForbidden, u.RequestedBy, verb)
	}
	return nil
}

// Reject closes a pending change without applying it, or a failed change that wrote nothing that can be undone (one a
// hold stopped, say). A note is mandatory.
func (e *Engine) Reject(ctx context.Context, id, by, note string) (model.Change, error) {
	if strings.TrimSpace(note) == "" {
		return model.Change{}, fmt.Errorf("%w: a note is required when rejecting", ErrInvalid)
	}
	from := model.StatusPending
	if c, err := e.Store.GetChange(ctx, id); err == nil && c.Status == model.StatusFailed {
		e.failedMu.Lock()
		defer e.failedMu.Unlock()
		if c, err = e.Store.GetChange(ctx, id); err != nil {
			return c, err
		}
		if err := e.failedOpen(ctx, c); err != nil {
			return c, err
		}
		if err := rejectableFailed(c); err != nil {
			return c, err
		}
		from = model.StatusFailed
	}
	c, err := e.decide(ctx, id, from, model.StatusRejected, by, note, "change.reject")
	if err == nil && c.Type == model.ChangeLink && c.Payload.Link != nil {
		// "Not this person": never propose these accounts for this identity again.
		var guids []string
		for _, cand := range c.Payload.Link.Candidates {
			if c.Payload.Link.Chosen == "" || strings.EqualFold(cand.ObjectGUID, c.Payload.Link.Chosen) {
				guids = append(guids, cand.ObjectGUID)
			}
		}
		if rerr := e.Store.AddIdentityLinkRejects(ctx, c.IdentityID, guids...); rerr != nil {
			e.Log.Error("record rejected link", "change", c.ID, "error", rerr)
		} else {
			e.audit(ctx, by, "identity.link_reject", "identity", c.IdentityID, map[string]any{"change": c.ID, "accounts": guids})
		}
	}
	return c, err
}

// Retry re-queues a failed change. A failed undo change needs what approving it needed: the typed confirmation and,
// with undo.second_person, someone other than the requester. A change with an undo of its own (waiting, running,
// failed or done) is not retried: the retry would write again what the undo takes back.
func (e *Engine) Retry(ctx context.Context, id, by, note, confirm string) (model.Change, error) {
	e.failedMu.Lock()
	defer e.failedMu.Unlock()
	c, err := e.Store.GetChange(ctx, id)
	if err != nil {
		return c, err
	}
	if c.Status == model.StatusFailed { // anything else: decide reports the conflict
		if err := e.failedOpen(ctx, c); err != nil {
			return c, err
		}
		if c.Type == model.ChangeUndo {
			if c.Payload.Undo == nil {
				return c, fmt.Errorf("%w: this undo change has no undo details", ErrInvalid)
			}
			if err := e.checkUndoDecision(ctx, c, by, confirm, "retry"); err != nil {
				return c, err
			}
		}
	}
	return e.decide(ctx, id, model.StatusFailed, model.StatusApproved, by, note, "change.retry")
}

// rejectableFailed refuses rejecting failed change c unless it is known to have written nothing: only update and
// cloud group changes record what a failed attempt wrote, and only when the last attempt gave a result of its own.
func rejectableFailed(c model.Change) error {
	if c.Type != model.ChangeUpdate && c.Type != model.ChangeCloudGroups {
		return fmt.Errorf("%w: a failed %s change may have done part of its work, so it is not rejected; check the account, then retry it", ErrInvalid, c.Type)
	}
	st := c.AppliedState
	switch {
	case st == nil || st.Attempt != c.Attempts:
		return fmt.Errorf("%w: the last attempt of this change ended without a result of its own (interrupted, or the whole call failed), so it may have written something; check the account, then retry it", store.ErrConflict)
	case wrotePart(st.Before):
		return fmt.Errorf("%w: part of this change was written before it failed; undo that part, or retry the change", store.ErrConflict)
	}
	return nil
}

// failedOpen refuses a decision about failed change c once an undo of it exists (waiting, approved, running or failed)
// or it was undone in whole or part: from then on the undo, not the change, says what happens to the account.
func (e *Engine) failedOpen(ctx context.Context, c model.Change) error {
	if c.UndoneBy != "" || len(c.UndoneItems) > 0 {
		return fmt.Errorf("%w: this change was undone (in whole or part); it can no longer be retried or rejected", store.ErrConflict)
	}
	if c.UndoPending != "" || len(c.UndoPendingItems) > 0 {
		return fmt.Errorf("%w: an undo of this change is waiting or running; decide about the undo instead", store.ErrConflict)
	}
	failed, err := e.Store.ListChangesWithStatus(ctx, model.StatusFailed)
	if err != nil {
		return err
	}
	for _, f := range failed {
		if f.Type == model.ChangeUndo && f.Payload.Undo != nil && f.Payload.Undo.Of == c.ID {
			return fmt.Errorf("%w: an undo of this change failed (change %s); retry that undo, or request a new one (it replaces the failed one)", store.ErrConflict, f.ID)
		}
	}
	return nil
}

func (e *Engine) decide(ctx context.Context, id, from, to, by, note, action string) (model.Change, error) {
	if err := e.Store.TransitionChange(ctx, id, from, to, by, note); err != nil {
		if errors.Is(err, store.ErrConflict) {
			c, gerr := e.Store.GetChange(ctx, id)
			if gerr != nil {
				return model.Change{}, gerr
			}
			return c, fmt.Errorf("%w: change is %s, expected %s", store.ErrConflict, c.Status, from)
		}
		return model.Change{}, err
	}
	e.audit(ctx, by, action, "change", id, map[string]any{"note": note})
	if to == model.StatusApproved {
		e.Kick()
	}
	return e.Store.GetChange(ctx, id)
}

// ---- execution -------------------------------------------------------------------

var executionOrder = []string{model.ChangeLink, model.ChangeCreate, model.ChangeUpdate, model.ChangeEnable, model.ChangeDisable, model.ChangeCloudGroups, model.ChangeDelete, model.ChangeUndo}

// ExecuteChunk caps the items sent to one PowerShell invocation, so a large batch (the first load of a
// whole HR population) never runs into the script timeout as a single all-or-nothing call.
var ExecuteChunk = 50

// execResult summarises one executor pass.
type execResult struct {
	applied, failed, deferred int
	failures                  []string // "type display (external id): error" for notifications
}

// Execute applies every approved change. It returns how many were applied and failed.
func (e *Engine) Execute(ctx context.Context) (int, error) {
	r, err := e.executeCounted(ctx)
	return r.applied + r.failed, err
}

func (e *Engine) executeCounted(ctx context.Context) (res execResult, err error) {
	e.execMu.Lock()
	defer e.execMu.Unlock()
	defer func() { e.notifyExecution(ctx, res) }()

	settings, err := e.Store.GetSettings(ctx)
	if err != nil {
		return res, err
	}
	if settings.Engine.DryRun {
		return res, nil // never write to AD while in dry-run, even if something was approved earlier
	}

	approved, err := e.Store.ListChangesWithStatus(ctx, model.StatusApproved)
	if err != nil {
		return res, err
	}
	byType := map[string][]model.Change{}
	for _, c := range approved {
		byType[c.Type] = append(byType[c.Type], c)
	}

	if dels := byType[model.ChangeDelete]; len(dels) > 0 && settings.Engine.MaxDeletesPerDay > 0 {
		done, err := e.Store.CountAppliedSince(ctx, model.ChangeDelete, e.Now().Add(-24*time.Hour))
		if err != nil {
			return res, err
		}
		allowed := max(settings.Engine.MaxDeletesPerDay-done, 0)
		if len(dels) > allowed {
			// Oldest approvals go first; the rest stay approved and are picked up when the window allows.
			res.deferred = len(dels) - allowed
			byType[model.ChangeDelete] = dels[:allowed]
		}
	}

	for _, typ := range executionOrder {
		batch := byType[typ]
		for start := 0; start < len(batch); start += ExecuteChunk {
			chunk := batch[start:min(start+ExecuteChunk, len(batch))]
			if err := e.applyBatch(ctx, settings, typ, chunk, &res); err != nil {
				return res, err
			}
		}
	}
	return res, nil
}

func (e *Engine) applyBatch(ctx context.Context, s model.Settings, typ string, batch []model.Change, res *execResult) error {
	// Claim each change (approved -> applying). Anyone who lost a race is skipped.
	var claimed []model.Change
	for _, c := range batch {
		if err := e.Store.TransitionChange(ctx, c.ID, model.StatusApproved, model.StatusApplying, "system", ""); err != nil {
			if errors.Is(err, store.ErrConflict) {
				continue
			}
			e.releaseClaimed(claimed, err)
			return err
		}
		claimed = append(claimed, c)
	}
	if len(claimed) == 0 {
		return nil
	}
	// A hold taken after the approval (a Manual pin) still wins: such a change fails with the hold named, for a person
	// to look at, instead of being applied.
	holds, err := e.Store.ActiveHolds(ctx, e.Now())
	if err != nil {
		e.releaseClaimed(claimed, err)
		return err
	}
	free := claimed[:0:0]
	for _, c := range claimed {
		if h := heldChange(c, holds[c.IdentityID], e.Now()); h != nil {
			r := ad.Result{ChangeID: c.ID, Status: ad.StatusFailed, Error: heldText(h)}
			e.recordResult(ctx, c, r, nil, true)
			res.failed++
			res.failures = append(res.failures, fmt.Sprintf("%s %s (%s): %s", c.Type, c.Display, c.ExternalID, r.Error))
			continue
		}
		free = append(free, c)
	}
	if claimed = free; len(claimed) == 0 {
		return nil
	}

	opts := ad.ActionOpts{Server: s.AD.Server, IDAttribute: s.AD.IDAttribute}
	ids := make([]string, len(claimed))
	for i, c := range claimed {
		ids[i] = c.ID
	}

	var results []ad.Result
	var callErr error
	refused := map[string]ad.Result{}        // changes failed before the AD call (their own reason wins over callErr)
	wrote := map[string]map[string]*string{} // attribute values each change writes (nil = cleared), kept for undo
	switch typ {
	case model.ChangeCreate:
		items := make([]ad.CreateItem, 0, len(claimed))
		for _, c := range claimed {
			pw, mustChange, msg, perr := e.initialPassword(ctx, s, c)
			if perr != nil {
				e.releaseClaimed(claimed, perr)
				return perr
			}
			if msg != "" {
				refused[c.ID] = ad.Result{ChangeID: c.ID, Status: ad.StatusFailed, Error: msg}
				continue
			}
			items = append(items, ad.CreateItem{
				ChangeID: c.ID, ExternalID: c.ExternalID, OU: c.Payload.OU, Candidates: c.Payload.Candidates,
				Attributes: c.Payload.Attributes, Groups: c.Payload.Groups, Password: pw,
				Enabled: s.NewUser.Enabled, ChangePasswordAtLogon: mustChange,
			})
		}
		if len(items) > 0 {
			results, callErr = e.AD.Create(ctx, opts, items)
		}
	case model.ChangeUpdate:
		items := make([]ad.UpdateItem, 0, len(claimed))
		for _, c := range claimed {
			set := make(map[string]string, len(c.Payload.Set))
			for k, d := range c.Payload.Set {
				set[k] = d.To
			}
			wrote[c.ID] = wroteBy(c.Payload)
			items = append(items, ad.UpdateItem{ChangeID: c.ID, ExternalID: c.ExternalID, ObjectGUID: c.Payload.ObjectGUID,
				Set: set, Clear: c.Payload.Clear, AddGroups: c.Payload.AddGroups, RemoveGroups: c.Payload.RemoveGroups, MoveTo: c.Payload.MoveTo})
		}
		results, callErr = e.AD.Update(ctx, opts, items)
	case model.ChangeEnable:
		items := make([]ad.EnableItem, 0, len(claimed))
		for _, c := range claimed {
			items = append(items, ad.EnableItem{ChangeID: c.ID, ExternalID: c.ExternalID, ObjectGUID: c.Payload.ObjectGUID, MoveTo: c.Payload.MoveTo, AddGroups: c.Payload.AddGroups, RemoveGroups: c.Payload.RemoveGroups})
		}
		results, callErr = e.AD.Enable(ctx, opts, items)
	case model.ChangeDisable:
		items := make([]ad.DisableItem, 0, len(claimed))
		for _, c := range claimed {
			desc := "Disabled by IDLifecycle on " + e.Now().UTC().Format("2006-01-02") + " (no longer active in source)"
			wrote[c.ID] = map[string]*string{"description": &desc}
			items = append(items, ad.DisableItem{ChangeID: c.ID, ExternalID: c.ExternalID, ObjectGUID: c.Payload.ObjectGUID,
				MoveTo: c.Payload.MoveTo, RemoveGroups: c.Payload.RemoveGroups, AddGroups: c.Payload.AddGroups, Description: desc})
		}
		results, callErr = e.AD.Disable(ctx, opts, items)
	case model.ChangeDelete:
		items := make([]ad.RemoveItem, 0, len(claimed))
		for _, c := range claimed {
			items = append(items, ad.RemoveItem{ChangeID: c.ID, ExternalID: c.ExternalID, ObjectGUID: c.Payload.ObjectGUID})
		}
		results, callErr = e.AD.Remove(ctx, opts, items)
	case model.ChangeLink:
		items := make([]ad.LinkItem, 0, len(claimed))
		for _, c := range claimed {
			ch, ok := c.Payload.Link.ChosenCandidate()
			if !ok {
				refused[c.ID] = ad.Result{ChangeID: c.ID, Status: ad.StatusFailed, Error: "no account chosen"}
				continue
			}
			items = append(items, ad.LinkItem{ChangeID: c.ID, ObjectGUID: ch.ObjectGUID, ExternalID: c.ExternalID, ExpectedExternalID: ch.ExternalID, Rename: c.Payload.Link.Rename})
		}
		if len(items) > 0 {
			results, callErr = e.AD.Link(ctx, opts, items)
		}
	case model.ChangeCloudGroups:
		conn, err := e.cloudConnection(s)
		if err != nil {
			callErr = err
			break
		}
		items := make([]cloud.SetItem, 0, len(claimed))
		for _, c := range claimed {
			items = append(items, cloud.SetItem{ChangeID: c.ID, ExternalID: c.ExternalID, UserID: c.Payload.CloudUserID,
				Add: c.Payload.CloudAdd, Remove: c.Payload.CloudRemove, RemoveAll: c.Payload.CloudRemoveAll, Keep: c.Payload.CloudKeep})
		}
		results, callErr = e.Cloud.SetGroups(ctx, conn, false, items)
	case model.ChangeUndo:
		for _, c := range claimed {
			wrote[c.ID] = wroteBy(c.Payload)
		}
		results = e.runUndo(ctx, s, claimed, false)
	default:
		callErr = fmt.Errorf("unknown change type %q", typ)
	}

	byID := make(map[string]ad.Result, len(results))
	for _, r := range results {
		byID[r.ChangeID] = r
	}

	for _, c := range claimed {
		r, known := refused[c.ID]
		switch {
		case known:
		case callErr != nil:
			r = ad.Result{ChangeID: c.ID, Status: ad.StatusFailed, Error: callErr.Error()}
		default:
			if r, known = byID[c.ID]; !known {
				r = ad.Result{ChangeID: c.ID, Status: ad.StatusFailed, Error: "no result returned"}
			}
		}
		e.recordResult(ctx, c, r, wrote[c.ID], known)
		if r.OK() {
			res.applied++
		} else {
			res.failed++
			res.failures = append(res.failures, fmt.Sprintf("%s %s (%s): %s", c.Type, c.Display, c.ExternalID, firstNonEmpty(r.Error, r.Message, "failed")))
		}
	}

	if callErr != nil {
		e.Log.Error("AD action failed", "type", typ, "count", len(claimed), "error", callErr)
	}
	return nil
}

// initialPassword makes the password for one create: random, or new_user.password_template rendered from the
// identity's source record (then change-at-logon is forced). A template that fails or produces a password AD would
// refuse returns msg (the change fails on its own; the reason never contains the password); err is returned only
// for failures that should stop the batch (no randomness).
func (e *Engine) initialPassword(ctx context.Context, s model.Settings, c model.Change) (pw string, mustChange bool, msg string, err error) {
	if s.NewUser.PasswordMode != model.PasswordModeTemplate {
		pw, err = GeneratePassword(s.NewUser.PasswordLength)
		return pw, s.NewUser.ChangePasswordAtLogon, "", err
	}
	id, err := e.Store.GetIdentity(ctx, c.IdentityID)
	if err != nil {
		return "", true, "initial password: cannot load the identity record: " + err.Error(), nil
	}
	pw, err = RenderPassword(s.NewUser.PasswordTemplate, id.Attrs)
	if err != nil {
		// The template's own error quotes the template, and change errors are shown to every viewer: say what went
		// wrong in general words only. The detail stays in the service log.
		e.Log.Warn("initial password template failed", "change", c.ID, "error", err)
		return "", true, "initial password: new_user.password_template could not be rendered for this person " +
			"(a function failed, or a field it uses has an unusable value); test the template under Settings and see the service log", nil
	}
	sam := ""
	if len(c.Payload.Candidates) > 0 {
		sam = c.Payload.Candidates[0].Sam
	}
	if cerr := CheckInitialPassword(pw, sam); cerr != nil {
		return "", true, cerr.Error() + " (fix new_user.password_template)", nil
	}
	return pw, true, "", nil
}

// releaseClaimed fails changes that were claimed but never sent to AD so they do not sit in
// "applying" until the next restart. It uses a fresh context because the caller may be shutting down.
func (e *Engine) releaseClaimed(claimed []model.Change, cause error) {
	for _, c := range claimed {
		if err := e.Store.FinishChange(context.Background(), c.ID, model.StatusFailed, "not attempted: "+cause.Error()); err != nil {
			e.Log.Error("release claimed change", "change", c.ID, "error", err)
		}
	}
}

// recordResult finishes the change and updates the identity link. known says r is this change's own outcome (the
// script's result for the item, or a refusal before anything was sent), not a whole-call error or a missing result.
func (e *Engine) recordResult(ctx context.Context, c model.Change, r ad.Result, wrote map[string]*string, known bool) {
	status, msg := model.StatusApplied, ""
	if !r.OK() {
		status = model.StatusFailed
		msg = firstNonEmpty(r.Error, r.Message, "failed")
	}
	// The state before the change is kept for undo: of an applied change, and of a failed update or cloud group
	// change whose outcome is known (the scripts report what they actually wrote, possibly nothing). It is written
	// with the status, in one transaction.
	var st *model.AppliedState
	switch {
	case status == model.StatusApplied && r.Status == ad.StatusApplied && r.Before != nil:
		st = &model.AppliedState{Before: *r.Before}
	case status == model.StatusFailed && known && (c.Type == model.ChangeUpdate || c.Type == model.ChangeCloudGroups):
		st = &model.AppliedState{}
		if r.Before != nil {
			st.Before = *r.Before
		}
	}
	if st != nil {
		st.ObjectGUID, st.DN, st.Sam, st.UPN = firstNonEmpty(r.ObjectGUID, c.Payload.ObjectGUID), r.DN, r.Sam, r.UPN
		st.Wrote, st.At, st.Attempt = wrote, e.Now(), c.Attempts+1 // the claim counted this attempt
		if prev, err := e.Store.GetChange(ctx, c.ID); err == nil && prev.AppliedState != nil {
			st.Before = mergeBefore(prev.AppliedState.Before, st.Before) // an earlier attempt wrote part of it already
		}
	}
	if err := e.Store.FinishChangeState(ctx, c.ID, status, msg, st); err != nil {
		// The row stays applying; Recover fails it at the next start with "verify the account in AD".
		e.Log.Error("finish change", "change", c.ID, "error", err)
	}
	action := "change.applied"
	if status == model.StatusFailed {
		action = "change.failed"
	}
	e.audit(ctx, "system", action, "change", c.ID, map[string]any{
		"type": c.Type, "external_id": c.ExternalID, "identity_id": c.IdentityID, "result": r.Status, "message": r.Message, "error": msg, "dn": r.DN,
		"sam": r.Sam, "upn": r.UPN,
	})
	if c.Type == model.ChangeUndo {
		if r.OK() {
			e.finishUndo(ctx, c, r)
		}
		return
	}

	if c.Type == model.ChangeCloudGroups {
		if r.OK() && c.Payload.CloudRemoveAll {
			e.markCloudRemovedAll(ctx, c.IdentityID)
		}
		return
	}
	// Link whenever AD gave us an object, even on partial failure, so the next run does not try to re-create it.
	if r.ObjectGUID == "" && !(r.OK() && c.Type == model.ChangeDelete) {
		return
	}
	if c.Type == model.ChangeLink && !r.OK() {
		return // the account was not handed over (wrong id attribute, name taken...): leave both records as they are
	}
	id, err := e.Store.GetIdentity(ctx, c.IdentityID)
	if err != nil {
		e.Log.Error("load identity after apply", "identity", c.IdentityID, "error", err)
		return
	}
	prev := id
	now := e.Now()
	if r.ObjectGUID != "" {
		id.ADGUID = r.ObjectGUID
	}
	if r.DN != "" {
		id.ADDN = r.DN
	}
	if r.Sam != "" {
		id.ADSam = r.Sam
	}
	if id.Applied == nil {
		id.Applied = map[string]string{}
	}

	switch c.Type {
	case model.ChangeCreate:
		id.State = model.StateLinked
		if r.OK() {
			for k, v := range c.Payload.Attributes {
				setApplied(id.Applied, k, v)
			}
			if c.Payload.Placement != "" {
				setApplied(id.Applied, placementKey, c.Payload.Placement)
			}
		}
	case model.ChangeUpdate:
		if r.OK() && c.Payload.MoveTo != "" && (c.Payload.Placement != "" || c.Payload.NeedsOU) {
			setApplied(id.Applied, placementKey, c.Payload.Placement)
		}
		if r.OK() {
			for k, d := range c.Payload.Set {
				setApplied(id.Applied, k, d.To)
			}
			for _, k := range c.Payload.Clear {
				setApplied(id.Applied, k, "")
			}
		}
	case model.ChangeDisable:
		if r.OK() {
			id.State, id.DisabledAt = model.StateDisabled, &now
		}
	case model.ChangeEnable:
		if r.OK() {
			id.State, id.DisabledAt = model.StateLinked, nil
		}
	case model.ChangeDelete:
		if r.OK() {
			id.State, id.ADGUID, id.ADDN, id.ADSam, id.DisabledAt = model.StateDeleted, "", "", "", nil
			id.Applied = map[string]string{}
		}
	}
	if c.Type == model.ChangeLink {
		ch, _ := c.Payload.Link.ChosenCandidate()
		id.State, id.DisabledAt = model.StateLinked, nil
		if !ch.Enabled {
			id.State = model.StateDisabled
		}
		id.Applied = map[string]string{} // nothing was written by this service for this record yet
		if err := e.Store.SetIdentityLinkDecision(ctx, id.ID, ""); err != nil {
			e.Log.Error("clear link decision", "identity", id.ID, "error", err)
		}
		if ch.IdentityID != "" {
			e.retire(ctx, ch.IdentityID, id)
		}
	}
	if err := e.Store.UpdateIdentity(ctx, id); err != nil {
		e.Log.Error("update identity after apply", "identity", id.ID, "error", err)
		return
	}
	if c.Type == model.ChangeDelete && r.OK() {
		// The permanent record of the account: the identity row stays, and this row says what the account was.
		d := stateDetail(prev, id, c.ID, c.Type)
		d["ad_guid"], d["ad_dn"], d["ad_sam"], d["ad_upn"] = prev.ADGUID, prev.ADDN, prev.ADSam, r.UPN
		d["attributes"] = prev.Applied
		e.identityAudit(ctx, "system", ActAccountDeleted, id, d)
		return
	}
	e.noteState(ctx, prev, id, c.ID, c.Type)
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

// Character sets for generated passwords (no visually ambiguous characters).
const (
	pwUpper  = "ABCDEFGHJKLMNPQRSTUVWXYZ"
	pwLower  = "abcdefghijkmnopqrstuvwxyz"
	pwDigits = "23456789"
	pwSymbol = "!@#$%^&*-_=+?" // #nosec G101 -- the character set for generated passwords, not a credential
)

func pickChar(set string) (byte, error) {
	i, err := rand.Int(rand.Reader, big.NewInt(int64(len(set))))
	if err != nil {
		return 0, err
	}
	return set[i.Int64()], nil
}

// randomChars returns n characters from set (crypto/rand); n must be 1-64 (password templates call it).
func randomChars(set string, n int) (string, error) {
	if n < 1 || n > 64 {
		return "", fmt.Errorf("random length must be between 1 and 64, got %d", n)
	}
	out := make([]byte, n)
	for i := range out {
		c, err := pickChar(set)
		if err != nil {
			return "", err
		}
		out[i] = c
	}
	return string(out), nil
}

// GeneratePassword returns a random password that satisfies typical AD complexity rules
// (upper, lower, digit, symbol) using crypto/rand. It avoids visually ambiguous characters.
func GeneratePassword(n int) (string, error) {
	if n < 14 {
		n = 14
	}
	all := pwUpper + pwLower + pwDigits + pwSymbol

	out := make([]byte, 0, n)
	for _, set := range []string{pwUpper, pwLower, pwDigits, pwSymbol} {
		c, err := pickChar(set)
		if err != nil {
			return "", err
		}
		out = append(out, c)
	}
	for len(out) < n {
		c, err := pickChar(all)
		if err != nil {
			return "", err
		}
		out = append(out, c)
	}
	// Fisher-Yates shuffle so the guaranteed characters are not always first.
	for i := len(out) - 1; i > 0; i-- {
		j, err := rand.Int(rand.Reader, big.NewInt(int64(i+1)))
		if err != nil {
			return "", err
		}
		out[i], out[j.Int64()] = out[j.Int64()], out[i]
	}
	return string(out), nil
}

// retire marks the record whose account was handed to newOwner as merged: the planner skips it from now on, so
// the old record (a contractor entry, a former employee id) can never disable or delete the account.
func (e *Engine) retire(ctx context.Context, oldID string, newOwner model.Identity) {
	old, err := e.Store.GetIdentity(ctx, oldID)
	if err != nil {
		e.Log.Error("load the record that gave up its account", "identity", oldID, "error", err)
		return
	}
	old.State, old.MergedInto = model.StateMerged, newOwner.ID
	old.ADGUID, old.ADDN, old.ADSam, old.DisabledAt = "", "", "", nil
	old.Applied = map[string]string{}
	if err := e.Store.UpdateIdentity(ctx, old); err != nil {
		e.Log.Error("retire merged record", "identity", oldID, "error", err)
		return
	}
	e.audit(ctx, "system", "identity.merge", "identity", old.ID, map[string]any{
		"external_id": old.ExternalID, "source": old.SourceName, "merged_into": newOwner.ID, "new_external_id": newOwner.ExternalID,
	})
}
