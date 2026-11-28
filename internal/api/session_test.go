package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"idlifecycle/internal/model"
)

// backdateSession rewrites c's session as if it had started at created and was last used at lastSeen.
func (e *tenv) backdateSession(c *client, created, lastSeen time.Time) string {
	e.t.Helper()
	u, _ := url.Parse(e.srv.URL)
	var token string
	for _, ck := range c.http.Jar.Cookies(u) {
		if ck.Name == cookieName {
			token = ck.Value
		}
	}
	ctx := context.Background()
	hash := hashToken(token)
	se, err := e.st.GetSession(ctx, hash)
	if err != nil {
		e.t.Fatal(err)
	}
	se.CreatedAt, se.LastSeenAt, se.ExpiresAt = created, lastSeen, sessionExpiry(created, lastSeen)
	if err := e.st.DeleteSession(ctx, hash); err != nil {
		e.t.Fatal(err)
	}
	if err := e.st.CreateSession(ctx, se); err != nil {
		e.t.Fatal(err)
	}
	return hash
}

func sessionCookie(resp *http.Response) *http.Cookie {
	for _, ck := range resp.Cookies() {
		if ck.Name == cookieName {
			return ck
		}
	}
	return nil
}

func near(a, b time.Time) bool { d := a.Sub(b); return d > -time.Minute && d < time.Minute }

func TestSessionSlidesWithActivityUpToTheAbsoluteLimit(t *testing.T) {
	e := newTenv(t)
	c := e.login("viewer")
	ctx := context.Background()
	now := time.Now()

	// Background polling is served but neither slides the session nor re-issues the cookie.
	hash := e.backdateSession(c, now.Add(-2*time.Hour), now.Add(-10*time.Minute))
	before, _ := e.st.GetSession(ctx, hash)
	resp, _ := c.raw("GET", "/api/status", nil, map[string]string{backgroundHeader: "1"})
	want(t, "background poll", resp.StatusCode, 200)
	if ck := sessionCookie(resp); ck != nil {
		t.Errorf("a background poll must not re-issue the cookie: %+v", ck)
	}
	if after, _ := e.st.GetSession(ctx, hash); !after.ExpiresAt.Equal(before.ExpiresAt) || !after.LastSeenAt.Equal(before.LastSeenAt) {
		t.Errorf("a background poll must not slide the session: %+v -> %+v", before, after)
	}

	// Real use slides the idle timeout, and the cookie follows it.
	resp, _ = c.raw("GET", "/api/status", nil, nil)
	want(t, "active request", resp.StatusCode, 200)
	ck := sessionCookie(resp)
	if ck == nil || ck.MaxAge < int((sessionIdle-time.Minute).Seconds()) || ck.MaxAge > int(sessionIdle.Seconds()) || !ck.HttpOnly || ck.SameSite != http.SameSiteStrictMode {
		t.Fatalf("the cookie must be re-issued for another %s: %+v", sessionIdle, ck)
	}
	if after, _ := e.st.GetSession(ctx, hash); !near(after.ExpiresAt, now.Add(sessionIdle)) {
		t.Errorf("expires_at %s, want about now+%s", after.ExpiresAt, sessionIdle)
	}

	// Near the absolute limit, both stop at sign-in + sessionMax.
	created := now.Add(-sessionMax + 30*time.Minute)
	hash = e.backdateSession(c, created, now.Add(-10*time.Minute))
	resp, _ = c.raw("GET", "/api/status", nil, nil)
	want(t, "request near the limit", resp.StatusCode, 200)
	ck = sessionCookie(resp)
	if ck == nil || ck.MaxAge > 30*60 || ck.MaxAge < 28*60 {
		t.Fatalf("the cookie must end with the session's absolute limit (30 min left): %+v", ck)
	}
	if after, _ := e.st.GetSession(ctx, hash); !near(after.ExpiresAt, created.Add(sessionMax)) {
		t.Errorf("expires_at %s, want sign-in + %s (%s)", after.ExpiresAt, sessionMax, created.Add(sessionMax))
	}

	// Past it, the session is over whatever the cookie says.
	e.backdateSession(c, now.Add(-sessionMax-time.Minute), now.Add(-10*time.Minute))
	want(t, "past the absolute limit", c.do("GET", "/api/status", nil, nil), 401)
}

func TestPasswordTemplateIsForAdminsOnly(t *testing.T) {
	e := newTenv(t)
	admin, approver, viewer := e.login("admin"), e.login("approver"), e.login("viewer")

	var s model.Settings
	want(t, "admin get", admin.do("GET", "/api/settings", nil, &s), 200)
	if s.NewUser.PasswordTemplate == "" {
		t.Fatal("admins edit the password template and must see it")
	}
	for name, c := range map[string]*client{"viewer": viewer, "approver": approver} {
		var got model.Settings
		want(t, name+" get", c.do("GET", "/api/settings", nil, &got), 200)
		if got.NewUser.PasswordTemplate != "" {
			t.Errorf("%s sees the password template %q", name, got.NewUser.PasswordTemplate)
		}
		if got.Naming.SamTemplate == "" {
			t.Errorf("%s must still see the rest of the settings", name)
		}
	}

	// Viewers read the audit log, so a template change is recorded without the values.
	const tpl = "{{ upper (first .LastName 1) }}{{ random 8 }}-Secret1"
	s.NewUser.PasswordTemplate = tpl
	want(t, "admin saves", admin.do("PUT", "/api/settings", s, nil), 200)
	var again model.Settings
	admin.do("GET", "/api/settings", nil, &again)
	if again.NewUser.PasswordTemplate != tpl {
		t.Errorf("the template must round-trip for admins: %q", again.NewUser.PasswordTemplate)
	}
	events := mustAudit(t, e, "settings.update")
	detail, _ := json.Marshal(events[0].Detail)
	if strings.Contains(string(detail), "Secret1") || !strings.Contains(string(detail), "new_user.password_template") {
		t.Errorf("the audit must say the template changed, not what it is: %s", detail)
	}
}

func TestOnlyApproversForceAnADSnapshot(t *testing.T) {
	e := newTenv(t)
	admin, approver, viewer := e.login("admin"), e.login("approver"), e.login("viewer")
	e.seedSource(admin)
	e.runOnce(admin)
	var idents struct{ Items []struct{ ID string } }
	viewer.do("GET", "/api/identities", nil, &idents)
	if len(idents.Items) == 0 {
		t.Fatal("no identities")
	}
	path := "/api/identities/" + idents.Items[0].ID + "/managed"
	snapshots := func() int {
		n := 0
		for _, c := range e.fake.CallLog() {
			if c == "snapshot" {
				n++
			}
		}
		return n
	}

	want(t, "managed", viewer.do("GET", path, nil, nil), 200) // fills the cache
	n := snapshots()
	want(t, "viewer refresh", viewer.do("GET", path+"?refresh=1", nil, nil), 200)
	if snapshots() != n {
		t.Error("a viewer's refresh=1 must be answered from the cached snapshot")
	}
	want(t, "approver refresh", approver.do("GET", path+"?refresh=1", nil, nil), 200)
	if snapshots() != n+1 {
		t.Errorf("an approver's refresh=1 must read AD again (%d -> %d snapshots)", n, snapshots())
	}
}

func TestPasswordResetLiftsLockout(t *testing.T) {
	e := newTenv(t)
	admin := e.login("admin")
	c := e.client()
	for i := 0; i < lockThreshold; i++ {
		c.do("POST", "/api/auth/login", map[string]string{"username": "approver", "password": "nope-nope-nope"}, nil)
	}
	want(t, "locked", c.do("POST", "/api/auth/login", map[string]string{"username": "approver", "password": pw}, nil), 401)

	u, err := e.st.GetUserByName(context.Background(), "approver")
	if err != nil {
		t.Fatal(err)
	}
	want(t, "admin reset", admin.do("PUT", "/api/users/"+u.ID, map[string]any{"password": "a-fresh-start-pw"}, nil), 200)
	want(t, "signs in after the reset", c.do("POST", "/api/auth/login", map[string]string{"username": "approver", "password": "a-fresh-start-pw"}, nil), 200)
}

func TestLockedSignInCostsAPasswordCheck(t *testing.T) {
	var checks atomic.Int32
	orig := checkPassword
	checkPassword = func(hash, pw []byte) error { checks.Add(1); return orig(hash, pw) }
	t.Cleanup(func() { checkPassword = orig }) // runs after the test server is closed
	e := newTenv(t)
	c := e.client()
	login := func(user, pass string) int32 {
		checks.Store(0)
		c.do("POST", "/api/auth/login", map[string]string{"username": user, "password": pass}, nil)
		return checks.Load()
	}

	if n := login("ghost", "whatever-whatever"); n != 1 {
		t.Fatalf("unknown user: %d password checks, want 1", n)
	}
	for i := 0; i < lockThreshold; i++ {
		login("approver", "nope-nope-nope")
	}
	if n := login("approver", pw); n != 1 {
		t.Errorf("locked account: %d password checks, want 1 like an unknown user", n)
	}
	events := mustAudit(t, e, "auth.login_blocked")
	if len(events) != 1 {
		t.Errorf("the blocked sign-in must still be audited: %d", len(events))
	}
}
