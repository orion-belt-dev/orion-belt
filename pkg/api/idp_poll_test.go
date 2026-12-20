package api

import (
	"bytes"
	"context"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/orion-belt-dev/orion-belt/pkg/common"
)

const testRefreshKey = "poll tests only"

func pollEnv(t *testing.T, idp *fakeIdP) *env {
	t.Helper()
	e := oidcEnv(t, idp, func(c *common.OIDCConfig) {
		c.PollInterval = time.Minute
		c.RefreshTokenKey = testRefreshKey
	})
	e.expect(e.do(http.MethodPost, "/api/v1/admin/idp-group-mappings", e.adminKey, map[string]any{"group": "ops",
		"grant": map[string]any{"machine_id": e.machine.ID, "access_type": "ssh", "remote_users": []string{"deploy"}}}), http.StatusCreated)
	return e
}

func (e *env) poll() IdPPollResult {
	e.t.Helper()
	res, ran, err := e.srv.PollIdPGroups(context.Background())
	if !ran || err != nil {
		e.t.Fatalf("poll: ran=%v err=%v", ran, err)
	}
	return res
}

func signInAs(t *testing.T, e *env, idp *fakeIdP, groups ...string) {
	t.Helper()
	if got, _ := signIn(t, e, idp, map[string]any{"preferred_username": "alice", "groups": groups}); got != "" {
		t.Fatalf("sign-in refused: %q", got)
	}
}

func setGroups(idp *fakeIdP, groups ...string) {
	idp.mu.Lock()
	defer idp.mu.Unlock()
	idp.claims = map[string]any{"preferred_username": "alice", "groups": groups}
}

func TestIdPPoll_ConfigChecks(t *testing.T) {
	base := common.OIDCConfig{
		Enabled: true, Issuer: "https://idp.example.com", ClientID: "orion",
		RedirectURL: "https://gw.example.com" + oidcCallbackPath,
	}
	short := base
	short.PollInterval, short.RefreshTokenKey = 30*time.Second, testRefreshKey
	if _, err := newOIDCLogin(short); err == nil || !strings.Contains(err.Error(), "at least 1m") {
		t.Errorf("short interval: %v", err)
	}
	noKey := base
	noKey.PollInterval = time.Hour
	if _, err := newOIDCLogin(noKey); err == nil || !strings.Contains(err.Error(), "refresh_token_key") {
		t.Errorf("no key: %v", err)
	}
	ok := base
	ok.PollInterval, ok.RefreshTokenKey, ok.Scopes = time.Hour, testRefreshKey, []string{"groups"}
	login, err := newOIDCLogin(ok)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(login.cfg.Scopes, []string{"groups", "offline_access"}) {
		t.Errorf("scopes = %v", login.cfg.Scopes)
	}
	off, _ := newOIDCLogin(base)
	if slices.Contains(off.cfg.Scopes, "offline_access") {
		t.Error("offline_access requested with polling off")
	}
}

func TestIdPPoll_OffDoesNothing(t *testing.T) {
	idp := newFakeIdP(t)
	e := oidcEnv(t, idp, nil)
	if e.srv.IdPPollInterval() != 0 {
		t.Fatal("interval set with polling off")
	}
	if _, ran, err := e.srv.PollIdPGroups(context.Background()); ran || err != nil {
		t.Fatalf("ran=%v err=%v", ran, err)
	}
	signInAs(t, e, idp, "ops")
	if l, _ := e.store.ListIdPRefreshTokens(context.Background()); len(l) != 0 {
		t.Fatal("refresh token stored with polling off")
	}
}

// The poll applies group changes between sign-ins: removal and return.
func TestIdPPoll_AppliesGroupChanges(t *testing.T) {
	idp := newFakeIdP(t)
	e := pollEnv(t, idp)
	ctx := context.Background()
	if e.srv.IdPPollInterval() != time.Minute {
		t.Fatalf("interval = %s", e.srv.IdPPollInterval())
	}
	signInAs(t, e, idp, "ops")
	stored, _ := e.store.ListIdPRefreshTokens(ctx)
	if len(stored) != 1 || stored[0].UserID != e.alice.ID || stored[0].Subject != "idp-sub-1" {
		t.Fatalf("stored = %+v", stored)
	}
	if bytes.Contains(stored[0].Sealed, []byte("rt-1")) {
		t.Fatal("refresh token stored in plain text")
	}

	setGroups(idp)
	if res := e.poll(); res.Polled != 1 {
		t.Fatalf("result = %+v", res)
	}
	if g := grantsOf(t, e, e.alice.ID, e.machine.ID); len(g) != 0 {
		t.Fatalf("grant kept after leaving ops: %v", g)
	}
	rev := e.auditLogsFor("idp.grant.revoke")
	if len(rev) != 1 || rev[0].Metadata["trigger"] != "idp.poll" {
		t.Fatalf("revoke audit = %+v", rev)
	}
	setGroups(idp, "ops")
	e.poll()
	if g := grantsOf(t, e, e.alice.ID, e.machine.ID); !slices.Equal(g["ssh"], []string{"deploy"}) {
		t.Fatalf("grant not restored: %v", g)
	}
	if l, _ := e.store.ListIdPRefreshTokens(ctx); l[0].PolledAt == nil {
		t.Error("polled_at not recorded")
	}
}

func TestIdPPoll_RotatedTokensAreKept(t *testing.T) {
	idp := newFakeIdP(t)
	idp.rotate = true
	e := pollEnv(t, idp)
	signInAs(t, e, idp, "ops")
	setGroups(idp, "ops")
	for range 3 {
		if res := e.poll(); res.Polled != 1 || res.Revoked != 0 {
			t.Fatalf("result = %+v", res)
		}
	}
	if g := grantsOf(t, e, e.alice.ID, e.machine.ID); !slices.Equal(g["ssh"], []string{"deploy"}) {
		t.Fatalf("grants = %v", g)
	}
}

// A refused refresh token takes away everything the mappings gave.
func TestIdPPoll_RefusedTokenRevokes(t *testing.T) {
	idp := newFakeIdP(t)
	e := pollEnv(t, idp)
	ctx := context.Background()
	e.expect(e.do(http.MethodPost, "/api/v1/admin/idp-group-mappings", e.adminKey, map[string]any{"group": "ops-leads", "role": "operator"}), http.StatusCreated)
	signInAs(t, e, idp, "ops", "ops-leads")
	if u, _ := e.store.GetUser(ctx, e.alice.ID); u.EffectiveRole() != common.RoleOperator {
		t.Fatalf("role = %s", u.EffectiveRole())
	}
	idp.revokeRefreshTokens()
	if res := e.poll(); res.Revoked != 1 {
		t.Fatalf("result = %+v", res)
	}
	if g := grantsOf(t, e, e.alice.ID, e.machine.ID); len(g) != 0 {
		t.Fatalf("grants after refusal = %v", g)
	}
	if u, _ := e.store.GetUser(ctx, e.alice.ID); u.EffectiveRole() != common.RoleUser {
		t.Fatalf("mapped role kept: %s", u.EffectiveRole())
	}
	l := e.auditLogsFor("idp.poll.revoked")
	if len(l) != 1 || l[0].Metadata["reason"] != "invalid_grant" || l[0].Resource != "user:"+e.alice.ID {
		t.Fatalf("audit = %+v", l)
	}
	if left, _ := e.store.ListIdPRefreshTokens(ctx); len(left) != 0 {
		t.Fatalf("token kept after refusal: %+v", left)
	}
	// Nothing left to poll; signing in again brings the access back.
	if res := e.poll(); res != (IdPPollResult{}) {
		t.Fatalf("second round = %+v", res)
	}
	signInAs(t, e, idp, "ops")
	if g := grantsOf(t, e, e.alice.ID, e.machine.ID); !slices.Equal(g["ssh"], []string{"deploy"}) {
		t.Fatalf("grants after signing in again = %v", g)
	}
}

func TestIdPPoll_UserinfoAndMissingGroups(t *testing.T) {
	idp := newFakeIdP(t)
	idp.noRefreshIDToken = true
	e := pollEnv(t, idp)
	signInAs(t, e, idp, "ops")

	// Groups come from userinfo when the refresh has no ID token.
	setGroups(idp)
	if res := e.poll(); res.Polled != 1 {
		t.Fatalf("result = %+v", res)
	}
	if g := grantsOf(t, e, e.alice.ID, e.machine.ID); len(g) != 0 {
		t.Fatalf("userinfo groups not applied: %v", g)
	}

	// No groups claim at all: nothing changes.
	signInAs(t, e, idp, "ops")
	idp.mu.Lock()
	idp.claims = map[string]any{"preferred_username": "alice"}
	idp.mu.Unlock()
	if res := e.poll(); res.Skipped != 1 {
		t.Fatalf("result = %+v", res)
	}
	if g := grantsOf(t, e, e.alice.ID, e.machine.ID); !slices.Equal(g["ssh"], []string{"deploy"}) {
		t.Fatalf("absent claim revoked access: %v", g)
	}
}

func TestIdPPoll_SubjectChangeAndUnreadableToken(t *testing.T) {
	idp := newFakeIdP(t)
	e := pollEnv(t, idp)
	signInAs(t, e, idp, "ops")
	idp.mu.Lock()
	idp.tamper = func(c map[string]any) { c["sub"] = "someone-else" }
	idp.mu.Unlock()
	if res := e.poll(); res.Revoked != 1 {
		t.Fatalf("subject change: %+v", res)
	}
	idp.mu.Lock()
	idp.tamper = nil
	idp.mu.Unlock()

	signInAs(t, e, idp, "ops")
	// A changed refresh_token_key leaves the stored token unreadable.
	cfg := e.srv.oidc.cfg
	cfg.RefreshTokenKey = "another key"
	login, err := newOIDCLogin(cfg)
	if err != nil {
		t.Fatal(err)
	}
	e.srv.oidc.tokens = login.tokens
	if res := e.poll(); res.Revoked != 1 {
		t.Fatalf("unreadable: %+v", res)
	}
	l := e.auditLogsFor("idp.poll.revoked")
	var reasons []string
	for _, a := range l {
		reasons = append(reasons, a.Metadata["reason"].(string))
	}
	slices.Sort(reasons)
	if !slices.Equal(reasons, []string{"subject_changed", "token_unreadable"}) {
		t.Fatalf("revoke reasons = %v", reasons)
	}
}

func TestIdPPoll_ProviderDownKeepsAccess(t *testing.T) {
	idp := newFakeIdP(t)
	e := pollEnv(t, idp)
	signInAs(t, e, idp, "ops")
	idp.srv.Close()
	if _, ran, err := e.srv.PollIdPGroups(context.Background()); !ran || err == nil {
		t.Fatalf("ran=%v err=%v", ran, err)
	}
	if g := grantsOf(t, e, e.alice.ID, e.machine.ID); !slices.Equal(g["ssh"], []string{"deploy"}) {
		t.Fatalf("outage revoked access: %v", g)
	}
	if l, _ := e.store.ListIdPRefreshTokens(context.Background()); len(l) != 1 {
		t.Fatal("token dropped during an outage")
	}
}
