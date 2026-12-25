package api

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/orion-belt-dev/orion-belt/pkg/common"
	"github.com/orion-belt-dev/orion-belt/pkg/database"
)

// Once linked, the provider's subject decides who signs in, not the username
// claim, which people can often change.
func TestOIDC_SubjectIsBoundToTheAccount(t *testing.T) {
	idp := newFakeIdP(t)
	e := oidcEnv(t, idp, nil)
	login := func(sub, name string) resp {
		t.Helper()
		idp.mu.Lock()
		idp.claims["sub"], idp.claims["preferred_username"] = sub, name
		idp.mu.Unlock()
		location, cookie := startLogin(t, e)
		return e.do(http.MethodGet, idp.authorize(t, location), "", nil, "Cookie", cookie)
	}

	if got := ssoError(t, login("sub-alice", "alice")); got != "" {
		t.Fatalf("first login refused: %s", got)
	}
	if l := e.lastAudit("user.sso.link"); l.UserID != e.alice.ID || l.Metadata["subject"] != "sub-alice" {
		t.Errorf("link audit = %+v", l)
	}
	if got := ssoError(t, login("sub-mallory", "alice")); got != ssoErrIdentity {
		t.Errorf("another subject claiming alice: sso_error=%q", got)
	}
	if l := e.lastAudit("auth.login.oidc.denied"); l.Metadata["reason"] != "identity_mismatch" {
		t.Errorf("denied audit = %v", l.Metadata)
	}
	// Renamed at the provider: still alice, even under someone else's name.
	if got := ssoError(t, login("sub-alice", "bob")); got != "" {
		t.Errorf("renamed login refused: %s", got)
	}
	if l := e.lastAudit("auth.login.oidc"); l.UserID != e.alice.ID {
		t.Errorf("renamed login signed in %s", l.UserID)
	}

	if _, err := e.store.UnbindIdPIdentities(context.Background(), e.alice.ID); err != nil {
		t.Fatal(err)
	}
	if got := ssoError(t, login("sub-alice-2", "alice")); got != "" {
		t.Errorf("login after unlinking refused: %s", got)
	}
}

// failingStore fails the named calls.
type failingStore struct {
	database.Store
	fail map[string]bool
}

var errStoreDown = errors.New("store down")

func (f *failingStore) UpdateMachine(ctx context.Context, m *common.Machine) error {
	if f.fail["UpdateMachine"] {
		return errStoreDown
	}
	return f.Store.UpdateMachine(ctx, m)
}

func (f *failingStore) SetMachineConnection(ctx context.Context, id string, connected bool, seen *time.Time) (string, error) {
	if f.fail["SetMachineConnection"] {
		return "", errStoreDown
	}
	return f.Store.SetMachineConnection(ctx, id, connected, seen)
}

func (f *failingStore) GetUserByUsername(ctx context.Context, name string) (*common.User, error) {
	if f.fail["GetUserByUsername"] {
		return nil, errStoreDown
	}
	return f.Store.GetUserByUsername(ctx, name)
}

func (f *failingStore) BindIdPIdentity(ctx context.Context, userID, issuer, subject string) (bool, error) {
	if f.fail["BindIdPIdentity"] {
		return false, errStoreDown
	}
	return f.Store.BindIdPIdentity(ctx, userID, issuer, subject)
}

// A state change that was not stored is not reported as done, and a sign-in
// that could not be tied to its identity does not go through.
func TestStoreFailuresFailClosed(t *testing.T) {
	idp := newFakeIdP(t)
	e := oidcEnv(t, idp, nil)
	for _, call := range []string{"UpdateMachine", "SetMachineConnection"} {
		e.srv.store = &failingStore{Store: e.store, fail: map[string]bool{call: true}}
		e.expect(e.do("PUT", "/api/v1/admin/machines/"+e.machine.ID, e.adminKey, map[string]any{"admin_state": "active"}), 500)
	}
	for _, call := range []string{"GetUserByUsername", "BindIdPIdentity"} {
		e.srv.store = &failingStore{Store: e.store, fail: map[string]bool{call: true}}
		if got, _ := signIn(t, e, idp, map[string]any{"preferred_username": "alice"}); got != ssoErrUnavailable {
			t.Errorf("sign-in with %s failing: sso_error=%q", call, got)
		}
	}
}
