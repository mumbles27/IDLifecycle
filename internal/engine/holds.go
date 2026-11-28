package engine

import (
	"context"
	"fmt"
	"strings"
	"time"

	"idlifecycle/internal/model"
)

// lifecycleChange reports whether a change type moves an account through its lifecycle (what a state hold stops).
func lifecycleChange(typ string) bool {
	switch typ {
	case model.ChangeCreate, model.ChangeLink, model.ChangeDisable, model.ChangeEnable, model.ChangeDelete:
		return true
	}
	return false
}

// holdFor returns the active hold of identityID that covers kind/key (ou, state and all holds have no key), or nil.
func (pc *PlanContext) holdFor(identityID, kind, key string) *model.Hold {
	hs := pc.Holds[identityID]
	for i := range hs {
		h := &hs[i]
		if h.Kind != kind || !h.Active(pc.now()) {
			continue
		}
		if kind == model.HoldOU || kind == model.HoldState || kind == model.HoldAll || strings.EqualFold(strings.TrimSpace(h.Key), strings.TrimSpace(key)) {
			return h
		}
	}
	return nil
}

// hold reports whether an active hold of identityID covers kind/key, counting a suppressed item and remembering what the hold stopped (what, e.g. "would set title to
// 'Lead'"), so the console can say what IDLifecycle would do if the item were set back to Auto.
func (pc *PlanContext) hold(identityID, kind, key, what string) bool {
	h := pc.holdFor(identityID, kind, key)
	if h == nil {
		return false
	}
	pc.OnHold++
	pc.suppress(h.ID, what)
	return true
}

// suppress records what hold holdID kept the planner from doing.
func (pc *PlanContext) suppress(holdID, what string) {
	if what == "" {
		return
	}
	if pc.Suppressed == nil {
		pc.Suppressed = map[string][]string{}
	}
	pc.Suppressed[holdID] = append(pc.Suppressed[holdID], what)
}

// SuppressedText joins what one hold stopped in a run, capped for storage ("" = nothing).
func SuppressedText(lines []string) string {
	const maxLen = 1000
	t := strings.Join(lines, "; ")
	if r := []rune(t); len(r) > maxLen {
		t = string(r[:maxLen-1]) + "…"
	}
	return t
}

// dropHeldMove removes a planned OU move (and an OU choice) from an update, disable or enable when the identity has an
// ou hold.
func (pc *PlanContext) dropHeldMove(identityID string, p *Planned) {
	if p.Payload.MoveTo == "" && !p.Payload.NeedsOU {
		return
	}
	what := "would move the account to " + p.Payload.MoveTo
	if p.Payload.MoveTo == "" {
		what = "would ask for an OU (" + p.Payload.OUReason + ")"
	}
	if !pc.hold(identityID, model.HoldOU, "", what) {
		return
	}
	p.Payload.MoveTo, p.Payload.NeedsOU, p.Payload.OUReason, p.Payload.Placement = "", false, "", ""
	kept := p.Summary[:0]
	for _, l := range p.Summary {
		if !strings.HasPrefix(l, "Move ") && !strings.HasPrefix(l, "Choose an OU") {
			kept = append(kept, l)
		}
	}
	p.Summary = kept
}

// dropHeldGroups removes the AD groups (DNs) the identity has group holds for; verb starts the suppressed text
// ("would add to group ").
func (pc *PlanContext) dropHeldGroups(identityID string, dns []string, verb string) []string {
	var out []string
	for _, g := range dns {
		if pc.hold(identityID, model.HoldGroup, g, verb+shortCN(g)) {
			continue
		}
		out = append(out, g)
	}
	return out
}

// dropHeldCloud removes cloud group ids that the identity has cloud_group holds for. verb says what the plan would
// have done ("add to" / "remove from"); label names a group for people.
func dropHeldCloud(pc *PlanContext, identityID string, ids []string, verb string, label func(string) string) []string {
	var out []string
	for _, g := range ids {
		if pc.hold(identityID, model.HoldCloudGroup, g, "would "+verb+" Entra group "+label(g)) {
			continue
		}
		out = append(out, g)
	}
	return out
}

// heldWhole reports whether a person-level hold stops plan p for identity id: an `all` hold stops everything, a
// `state` hold stops lifecycle changes. It records what was stopped, and an inactive person whose disable or delete
// was stopped is remembered in ManualLeft (they left the source but keep an enabled account).
func (pc *PlanContext) heldWhole(id model.Identity, p *Planned) bool {
	if p == nil || p.Type == "" {
		return false
	}
	what := wouldText(p)
	h := pc.holdFor(id.ID, model.HoldAll, "")
	if h == nil && lifecycleChange(p.Type) {
		h = pc.holdFor(id.ID, model.HoldState, "")
	}
	if h == nil {
		return false
	}
	pc.OnHold++
	pc.suppress(h.ID, what)
	if !id.Active && (p.Type == model.ChangeDisable || p.Type == model.ChangeDelete) {
		pc.ManualLeft = append(pc.ManualLeft, id.Display+" ("+id.ExternalID+")")
	}
	return true
}

// wouldText says in a few words what a plan would do (for a Manual pin's "IDLifecycle would ...").
func wouldText(p *Planned) string {
	switch p.Type {
	case model.ChangeCreate:
		return "would create an account"
	case model.ChangeLink:
		return "would link an existing account"
	case model.ChangeDisable:
		return "would disable the account"
	case model.ChangeEnable:
		return "would enable the account"
	case model.ChangeDelete:
		return "would delete the account"
	case model.ChangeCloudGroups:
		return "would change Entra / Microsoft 365 groups: " + strings.Join(capLines(p.Summary, 3), "; ")
	}
	return "would " + strings.ToLower(strings.Join(capLines(p.Summary, 3), "; "))
}

func capLines(lines []string, n int) []string {
	if len(lines) <= n {
		return lines
	}
	out := append([]string{}, lines[:n]...)
	return append(out, "…")
}

// recordSuppressed stores, for every hold in force, what this sync would have done without it (only when that text
// changed, so an unchanged run writes nothing). The impact preview never calls this.
func (e *Engine) recordSuppressed(ctx context.Context, holds map[string][]model.Hold, got map[string][]string) {
	for _, hs := range holds {
		for _, h := range hs {
			text := SuppressedText(got[h.ID])
			old := ""
			if h.Suppressed != nil {
				old = h.Suppressed.Summary
			}
			if text == old {
				continue
			}
			if err := e.Store.SetHoldSuppressed(ctx, h.ID, text, e.Now()); err != nil {
				e.Log.Warn("record what a hold stopped", "hold", h.ID, "error", err)
			}
		}
	}
}

// heldChange returns the active hold among holds (the change's identity's) that applying c would break, or nil. The
// executor asks this at claim time, so a Manual pin taken after the approval still stops the change. Undo changes are
// never held: taking a change back is what holds exist for.
func heldChange(c model.Change, holds []model.Hold, now time.Time) *model.Hold {
	if c.Type == model.ChangeUndo {
		return nil
	}
	p := c.Payload
	in := func(key string, lists ...[]string) bool {
		for _, l := range lists {
			for _, v := range l {
				if strings.EqualFold(strings.TrimSpace(v), strings.TrimSpace(key)) {
					return true
				}
			}
		}
		return false
	}
	for i := range holds {
		h := &holds[i]
		if !h.Active(now) {
			continue
		}
		var hit bool
		switch h.Kind {
		case model.HoldAll:
			hit = true
		case model.HoldState:
			hit = lifecycleChange(c.Type)
		case model.HoldAttribute:
			hit = in(h.Key, p.Clear, sortedKeys(p.Set), sortedKeys(p.Attributes))
		case model.HoldGroup:
			hit = in(h.Key, p.AddGroups, p.RemoveGroups, p.Groups)
		case model.HoldOU:
			hit = p.MoveTo != ""
		case model.HoldCloudGroup:
			// Removing every group removes the held one too, unless it is on the keep list.
			hit = in(h.Key, p.CloudAdd, p.CloudRemove) || (p.CloudRemoveAll && !in(h.Key, p.CloudKeep))
		}
		if hit {
			return h
		}
	}
	return nil
}

// heldText explains why the executor did not apply a change that a hold now covers.
func heldText(h *model.Hold) string {
	what := h.Kind
	switch h.Kind {
	case model.HoldAll:
		what = "the whole person (Manual)"
	case model.HoldState:
		what = "account state (no create, link, disable, enable or delete)"
	case model.HoldOU:
		what = "OU (no move)"
	default:
		what += " " + h.Key
	}
	t := fmt.Sprintf("not applied: a Manual hold on %s (set by %s) covers this change", what, orStr(h.CreatedBy, "someone"))
	if h.Reason != "" {
		t += fmt.Sprintf(" (%q)", h.Reason)
	}
	return t + ". Release the hold under Identities and retry, or reject this change"
}
