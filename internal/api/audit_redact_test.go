package api

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"idlifecycle/internal/ad"
)

// oldTemplateRow writes a settings.update row the way it was recorded before the password template was hidden:
// with its real old and new values.
func (e *tenv) oldTemplateRow(entityType, entityID string) {
	e.t.Helper()
	detail := map[string]any{
		"changes": map[string]any{
			passwordTemplatePath: map[string]any{"from": "{{ random 6 }}-OldSecret1", "to": "{{ random 6 }}-NewSecret2"},
			"schedule.kind":      map[string]any{"from": "interval", "to": "daily"},
		},
		"changed": []string{passwordTemplatePath, "schedule.kind"},
	}
	if err := e.st.AppendAudit(context.Background(), "admin", "settings.update", entityType, entityID, detail); err != nil {
		e.t.Fatal(err)
	}
}

func leaksTemplate(body string) bool {
	return strings.Contains(body, "OldSecret1") || strings.Contains(body, "NewSecret2")
}

func TestOldPasswordTemplateAuditIsRedactedForNonAdmins(t *testing.T) {
	e := newTenv(t)
	admin, viewer := e.login("admin"), e.login("viewer")
	e.oldTemplateRow("settings", "settings")

	get := func(c *client, path string) string {
		t.Helper()
		resp, body := c.raw("GET", path, nil, nil)
		want(t, path, resp.StatusCode, 200)
		return string(body)
	}
	for _, path := range []string{"/api/audit?action=settings.update", "/api/audit?action=settings.update&format=csv", "/api/tables/audit_log"} {
		if body := get(viewer, path); leaksTemplate(body) || !strings.Contains(body, "schedule.kind") {
			t.Errorf("viewer, %s: the template values must be redacted and the rest kept:\n%s", path, body)
		}
		if body := get(admin, path); !leaksTemplate(body) {
			t.Errorf("admin, %s: admins see the template anyway, so the row stays whole:\n%s", path, body)
		}
	}
	if body := get(viewer, "/api/audit?action=settings.update"); !strings.Contains(body, `"`+passwordTemplatePath+`":{"changed":true}`) {
		t.Errorf("the redacted row must still say the template changed: %s", body)
	}

	// The search box must not work as an oracle for the redacted values.
	var res struct{ Total int }
	for _, q := range []string{"NewSecret2", "-NewSecret2", "-nothing-matches-this"} {
		viewer.do("GET", "/api/audit?action=settings.update&q="+url.QueryEscape(q), nil, &res)
		if res.Total != 0 {
			t.Errorf("viewer search %q finds %d rows that hold the hidden template", q, res.Total)
		}
	}
	admin.do("GET", "/api/audit?q=NewSecret2", nil, &res)
	if res.Total != 1 {
		t.Errorf("admin search finds %d rows, want 1", res.Total)
	}
}

func TestOldPasswordTemplateAuditIsRedactedInIdentityHistory(t *testing.T) {
	e := newTenv(t)
	admin, viewer := e.login("admin"), e.login("viewer")
	e.seedSource(admin)
	e.runOnce(admin)
	var idents struct{ Items []struct{ ID string } }
	viewer.do("GET", "/api/identities", nil, &idents)
	if len(idents.Items) == 0 {
		t.Fatal("no identities")
	}
	id := idents.Items[0].ID
	// settings rows are not part of an identity's history; this row is written against the identity to check
	// that the history route redacts like the others.
	e.oldTemplateRow("identity", id)

	path := "/api/identities/" + id + "/history"
	if _, body := viewer.raw("GET", path, nil, nil); leaksTemplate(string(body)) {
		t.Errorf("viewer history leaks the template: %s", body)
	}
	if _, body := admin.raw("GET", path, nil, nil); !leaksTemplate(string(body)) {
		t.Errorf("admin history should show the row whole: %s", body)
	}
}

// slowAD makes snapshots take a while, so concurrent callers overlap.
type slowAD struct{ *ad.Fake }

func (s slowAD) Snapshot(ctx context.Context, req ad.SnapshotRequest) (*ad.Snapshot, error) {
	time.Sleep(200 * time.Millisecond)
	return s.Fake.Snapshot(ctx, req)
}

func TestManagedFieldsReadADOnceWhenTheCacheIsStale(t *testing.T) {
	e := newTenv(t)
	admin, viewer := e.login("admin"), e.login("viewer")
	e.seedSource(admin)
	// RunNow returns when the run's goroutine is done, so the engine fields can be swapped below without a race.
	if _, err := e.eng.RunNow(context.Background(), "manual", "test"); err != nil {
		t.Fatal(err)
	}
	var idents struct{ Items []struct{ ID string } }
	viewer.do("GET", "/api/identities", nil, &idents)
	if len(idents.Items) < 2 {
		t.Fatalf("want two identities, got %d", len(idents.Items))
	}
	snapshots := func() int {
		n := 0
		for _, c := range e.fake.CallLog() {
			if c == "snapshot" {
				n++
			}
		}
		return n
	}

	// Every snapshot so far is an hour old; the next read must go to AD, but only once.
	e.eng.Now = func() time.Time { return time.Now().Add(time.Hour) }
	e.eng.AD = slowAD{e.fake}
	n := snapshots()
	viewers := make([]*client, 6)
	for i := range viewers {
		viewers[i] = e.login("viewer")
	}
	var wg sync.WaitGroup
	codes := make([]int, len(viewers))
	for i, c := range viewers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			req, _ := http.NewRequest("GET", c.base+"/api/identities/"+idents.Items[i%2].ID+"/managed", nil)
			resp, err := c.http.Do(req)
			if err != nil {
				return
			}
			resp.Body.Close()
			codes[i] = resp.StatusCode
		}()
	}
	wg.Wait()
	for i, code := range codes {
		want(t, fmt.Sprintf("viewer %d", i), code, 200)
	}
	if got := snapshots() - n; got != 1 {
		t.Errorf("%d viewers opening identity pages read AD %d times, want once", len(codes), got)
	}
}
