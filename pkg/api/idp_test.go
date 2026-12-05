package api

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"

	"github.com/orion-belt-dev/orion-belt/pkg/common"
	"github.com/orion-belt-dev/orion-belt/pkg/database"
)

// signIn runs a whole provider sign-in with claims and returns the
// sso_error ("" on success) and, on success, a console session token.
func signIn(t *testing.T, e *env, idp *fakeIdP, claims map[string]any) (string, string) {
	t.Helper()
	idp.mu.Lock()
	idp.claims = claims
	idp.mu.Unlock()
	location, cookie := startLogin(t, e)
	cb := e.do(http.MethodGet, idp.authorize(t, location), "", nil, "Cookie", cookie)
	if got := ssoError(t, cb); got != "" {
		return got, ""
	}
	u, _ := url.Parse(cb.hdr.Get("Location"))
	r := e.do(http.MethodPost, "/api/v1/public/auth/browser-bootstrap/redeem", "", map[string]string{"code": u.Query().Get("code")})
	e.expect(r, http.StatusOK)
	return "", r.obj(t)["session_token"].(string)
}

func provisionEnv(t *testing.T, idp *fakeIdP, p common.OIDCProvisionConfig) *env {
	return oidcEnv(t, idp, func(c *common.OIDCConfig) {
		p.Enabled = true
		c.Provision = p
	})
}

func TestIdP_ProvisionConfigNeedsAnAllowList(t *testing.T) {
	_, err := newOIDCLogin(common.OIDCConfig{
		Enabled: true, Issuer: "https://idp.example.com", ClientID: "orion",
		RedirectURL: "https://gw.example.com" + oidcCallbackPath,
		Provision:   common.OIDCProvisionConfig{Enabled: true, DeniedGroups: []string{"x"}},
	})
	if err == nil || !strings.Contains(err.Error(), "allowed_domains or allowed_groups") {
		t.Fatalf("provisioning with no allow list: err = %v", err)
	}
	login, err := newOIDCLogin(common.OIDCConfig{
		Enabled: true, Issuer: "https://idp.example.com", ClientID: "orion",
		RedirectURL: "https://gw.example.com" + oidcCallbackPath,
		Provision:   common.OIDCProvisionConfig{Enabled: true, AllowedDomains: []string{" @Example.COM ", "example.com"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := login.cfg.Provision.AllowedDomains; !slices.Equal(got, []string{"example.com"}) || login.cfg.GroupsClaim != "groups" {
		t.Fatalf("normalized config = %+v", login.cfg)
	}
}

func TestIdP_ProvisionsFirstSignInWithinTheRules(t *testing.T) {
	idp := newFakeIdP(t)
	e := provisionEnv(t, idp, common.OIDCProvisionConfig{
		AllowedDomains: []string{"corp.example"},
		AllowedGroups:  []string{"orion-users"},
		DeniedGroups:   []string{"suspended"},
	})
	claims := func(user, email string, verified bool, groups ...string) map[string]any {
		c := map[string]any{"preferred_username": user, "email": email, "email_verified": verified}
		if groups != nil {
			c["groups"] = groups
		}
		return c
	}
	refused := []struct {
		name   string
		claims map[string]any
		reason string
	}{
		{"other domain", claims("dave", "dave@elsewhere.example", true, "orion-users"), "provision_domain"},
		{"unverified email", claims("dave", "dave@corp.example", false, "orion-users"), "provision_domain"},
		{"not in an allowed group", claims("dave", "dave@corp.example", true, "staff"), "provision_group"},
		{"no groups claim", claims("dave", "dave@corp.example", true), "provision_group"},
		{"denied group wins", claims("dave", "dave@corp.example", true, "orion-users", "suspended"), "provision_denied_group"},
		{"username the gateway would split", claims("dave+root", "dave@corp.example", true, "orion-users"), "provision_username"},
	}
	for _, tc := range refused {
		if got, _ := signIn(t, e, idp, tc.claims); got != ssoErrNoAccount {
			t.Errorf("%s: sso_error = %q, want %q", tc.name, got, ssoErrNoAccount)
		}
		if l := e.auditLogsFor("auth.login.oidc.denied"); len(l) == 0 || l[0].Metadata["reason"] != tc.reason {
			t.Errorf("%s: denial audit = %+v, want reason %s", tc.name, l, tc.reason)
		}
	}
	if _, err := e.store.GetUserByUsername(context.Background(), "dave"); err == nil {
		t.Fatal("a refused sign-in created the account")
	}

	got, token := signIn(t, e, idp, claims("dave", "dave@corp.example", true, "orion-users"))
	if got != "" {
		t.Fatalf("admitted sign-in refused: %q", got)
	}
	dave, err := e.store.GetUserByUsername(context.Background(), "dave")
	if err != nil || dave.Email != "dave@corp.example" || dave.EffectiveRole() != common.RoleUser || dave.PublicKey != "" {
		t.Fatalf("provisioned user = %+v, %v", dave, err)
	}
	me := e.do(http.MethodGet, "/api/v1/auth/me", "", nil, "X-Session-Token", token)
	e.expect(me, http.StatusOK)
	logs := e.auditLogsFor("user.provision")
	if len(logs) != 1 || logs[0].UserID != dave.ID || logs[0].Metadata["subject"] != "idp-sub-1" || logs[0].Metadata["method"] != "oidc" {
		t.Fatalf("provision audit = %+v", logs)
	}

	// The second sign-in finds the account and does not provision again.
	if got, _ := signIn(t, e, idp, claims("dave", "dave@corp.example", true, "orion-users")); got != "" {
		t.Fatalf("second sign-in refused: %q", got)
	}
	if n := len(e.auditLogsFor("user.provision")); n != 1 {
		t.Fatalf("provisioned %d times", n)
	}
}

func TestIdP_ProvisioningOffKeepsUnknownUsersOut(t *testing.T) {
	idp := newFakeIdP(t)
	e := oidcEnv(t, idp, nil)
	if got, _ := signIn(t, e, idp, map[string]any{"preferred_username": "erin", "groups": []string{"admins"}}); got != ssoErrNoAccount {
		t.Fatalf("sso_error = %q", got)
	}
	if _, err := e.store.GetUserByUsername(context.Background(), "erin"); err == nil {
		t.Fatal("account created with provisioning off")
	}
}

func TestIdP_MappingWritesAreAdminOnlyAndValidated(t *testing.T) {
	idp := newFakeIdP(t)
	e := oidcEnv(t, idp, nil)
	const path = "/api/v1/admin/idp-group-mappings"

	e.expect(e.do(http.MethodGet, path, e.aliceKey, nil), http.StatusForbidden)
	e.expect(e.do(http.MethodPost, path, e.operatorKey, map[string]any{"group": "g", "role": "admin"}), http.StatusForbidden)
	for name, body := range map[string]any{
		"no role or grant": map[string]any{"group": "g"},
		"no group":         map[string]any{"role": "user"},
		"unknown role":     map[string]any{"group": "g", "role": "root"},
		"unknown machine":  map[string]any{"group": "g", "grant": map[string]any{"machine_id": "nope", "access_type": "ssh", "remote_users": []string{"deploy"}}},
		"ssh without user": map[string]any{"group": "g", "grant": map[string]any{"machine_id": e.machine.ID, "access_type": "ssh"}},
		"both selectors": map[string]any{"group": "g", "grant": map[string]any{"machine_id": e.machine.ID,
			"machine_tags": map[string]string{"env": "prod"}, "access_type": "rdp"}},
	} {
		if r := e.do(http.MethodPost, path, e.adminKey, body); r.code != http.StatusBadRequest {
			t.Errorf("%s: status = %d %s", name, r.code, r.body)
		}
	}
	r := e.do(http.MethodPost, path, e.adminKey, map[string]any{"group": " dbas ", "role": "auditor"})
	e.expect(r, http.StatusCreated)
	id := r.obj(t)["id"].(string)
	if list := e.do(http.MethodGet, path, e.operatorKey, nil).list(t); len(list) != 1 || list[0]["group"] != "dbas" {
		t.Fatalf("list = %v", list)
	}
	e.expect(e.do(http.MethodPut, path+"/"+id, e.operatorKey, map[string]any{"group": "dbas", "role": "user"}), http.StatusForbidden)
	e.expect(e.do(http.MethodPut, path+"/missing", e.adminKey, map[string]any{"group": "dbas", "role": "user"}), http.StatusNotFound)
	e.expect(e.do(http.MethodDelete, path+"/"+id, e.operatorKey, nil), http.StatusForbidden)
	e.expect(e.do(http.MethodDelete, path+"/"+id, e.adminKey, nil), http.StatusNoContent)
	e.expect(e.do(http.MethodDelete, path+"/"+id, e.adminKey, nil), http.StatusNotFound)
	for _, action := range []string{"idp.mapping.create", "idp.mapping.delete"} {
		if l := e.auditLogsFor(action); len(l) != 1 || l[0].UserID != e.admin.ID || l[0].Metadata["group"] != "dbas" {
			t.Errorf("%s audit = %+v", action, l)
		}
	}
}

// grantsOf returns alice's active grants on machineID by access type.
func grantsOf(t *testing.T, e *env, userID, machineID string) map[string][]string {
	t.Helper()
	perms, err := e.store.ListUserPermissions(context.Background(), userID)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string][]string{}
	for _, p := range perms {
		if p.MachineID == machineID {
			users := slices.Clone(p.RemoteUsers)
			slices.Sort(users)
			out[p.AccessType] = users
		}
	}
	return out
}

func TestIdP_GroupsGrantAndRevokeOnSignIn(t *testing.T) {
	idp := newFakeIdP(t)
	e := oidcEnv(t, idp, nil)
	const path = "/api/v1/admin/idp-group-mappings"
	ctx := context.Background()

	dba := e.do(http.MethodPost, path, e.adminKey, map[string]any{"group": "prod-dba", "role": "operator",
		"grant": map[string]any{"machine_tags": map[string]string{"env": "prod"}, "access_type": "ssh", "remote_users": []string{"postgres"}}})
	e.expect(dba, http.StatusCreated)
	ops := e.do(http.MethodPost, path, e.adminKey, map[string]any{"group": "ops",
		"grant": map[string]any{"machine_id": e.machine.ID, "access_type": "ssh", "remote_users": []string{"deploy", "postgres"}}})
	e.expect(ops, http.StatusCreated)

	in := func(groups ...string) {
		t.Helper()
		if got, _ := signIn(t, e, idp, map[string]any{"preferred_username": "alice", "groups": groups}); got != "" {
			t.Fatalf("sign-in with %v refused: %q", groups, got)
		}
	}

	in("prod-dba", "unrelated")
	if g := grantsOf(t, e, e.alice.ID, e.machine.ID); !slices.Equal(g["ssh"], []string{"postgres"}) {
		t.Fatalf("grants after joining prod-dba = %v", g)
	}
	alice, _ := e.store.GetUser(ctx, e.alice.ID)
	if alice.EffectiveRole() != common.RoleOperator {
		t.Fatalf("role = %s, want operator", alice.EffectiveRole())
	}
	if l := e.auditLogsFor("idp.grant.add"); len(l) != 1 || l[0].UserID != e.alice.ID || l[0].Metadata["trigger"] != "auth.login.oidc" {
		t.Fatalf("grant audit = %+v", l)
	}

	// Two mappings on one machine share one grant with both sets of users.
	in("prod-dba", "ops")
	if g := grantsOf(t, e, e.alice.ID, e.machine.ID); !slices.Equal(g["ssh"], []string{"deploy", "postgres"}) {
		t.Fatalf("grants with both groups = %v", g)
	}

	// Leaving one group keeps the grant the other still justifies.
	in("ops")
	if g := grantsOf(t, e, e.alice.ID, e.machine.ID); !slices.Equal(g["ssh"], []string{"deploy", "postgres"}) {
		t.Fatalf("grants after leaving prod-dba = %v", g)
	}
	alice, _ = e.store.GetUser(ctx, e.alice.ID)
	if alice.EffectiveRole() != common.RoleUser {
		t.Fatalf("mapped role not taken back: %s", alice.EffectiveRole())
	}

	// Leaving every group takes the access away.
	in()
	if g := grantsOf(t, e, e.alice.ID, e.machine.ID); len(g) != 0 {
		t.Fatalf("grants after leaving every group = %v", g)
	}
	revoked := e.auditLogsFor("idp.grant.revoke")
	if len(revoked) != 1 || revoked[0].Resource != "machine:"+e.machine.ID || revoked[0].Metadata["user_id"] != e.alice.ID {
		t.Fatalf("revoke audit = %+v", revoked)
	}
	if changes := e.auditLogsFor("idp.role.change"); len(changes) != 2 || changes[0].Metadata["to"] != common.RoleUser {
		t.Fatalf("role change audit = %+v", changes)
	}
}

func TestIdP_HandMadeAccessIsLeftAlone(t *testing.T) {
	idp := newFakeIdP(t)
	e := oidcEnv(t, idp, nil)
	ctx := context.Background()
	const path = "/api/v1/admin/idp-group-mappings"
	e.expect(e.do(http.MethodPost, path, e.adminKey, map[string]any{"group": "ops", "role": "auditor",
		"grant": map[string]any{"machine_id": e.machine.ID, "access_type": "ssh", "remote_users": []string{"deploy"}}}), http.StatusCreated)

	// A grant and a role an admin gave by hand.
	e.expect(e.do(http.MethodPost, "/api/v1/admin/permissions", e.adminKey, map[string]any{
		"user_id": e.bob.ID, "machine_id": e.machine.ID, "access_type": "ssh", "remote_users": []string{"root"}}), http.StatusCreated)
	e.expect(e.do(http.MethodPut, "/api/v1/admin/users/"+e.bob.ID, e.adminKey, map[string]any{"role": "operator"}), http.StatusOK)

	for _, groups := range [][]string{{"ops"}, {}} {
		if got, _ := signIn(t, e, idp, map[string]any{"preferred_username": "bob", "groups": groups}); got != "" {
			t.Fatalf("sign-in refused: %q", got)
		}
		if g := grantsOf(t, e, e.bob.ID, e.machine.ID); !slices.Equal(g["ssh"], []string{"root"}) {
			t.Fatalf("groups %v: hand-made grant changed to %v", groups, g)
		}
		if bob, _ := e.store.GetUser(ctx, e.bob.ID); bob.EffectiveRole() != common.RoleOperator {
			t.Fatalf("groups %v: hand-set role changed to %s", groups, bob.EffectiveRole())
		}
	}
	if e.audited("idp.grant.add") || e.audited("idp.grant.revoke") || e.audited("idp.role.change") {
		t.Fatalf("sync touched hand-made access: %v", e.auditActions())
	}
}

func TestIdP_MappingChangesApplyToKnownUsers(t *testing.T) {
	idp := newFakeIdP(t)
	e := oidcEnv(t, idp, nil)
	ctx := context.Background()
	const path = "/api/v1/admin/idp-group-mappings"

	if got, _ := signIn(t, e, idp, map[string]any{"preferred_username": "alice", "groups": []string{"web"}}); got != "" {
		t.Fatalf("sign-in refused: %q", got)
	}

	// Creating a mapping applies it from the groups alice last signed in with.
	r := e.do(http.MethodPost, path, e.adminKey, map[string]any{"group": "web",
		"grant": map[string]any{"machine_tags": map[string]string{"env": "prod"}, "access_type": "ssh", "remote_users": []string{"www"}}})
	e.expect(r, http.StatusCreated)
	id := r.obj(t)["id"].(string)
	if g := grantsOf(t, e, e.alice.ID, e.machine.ID); !slices.Equal(g["ssh"], []string{"www"}) {
		t.Fatalf("grants after create = %v", g)
	}
	if l := e.auditLogsFor("idp.grant.add"); len(l) != 1 || l[0].UserID != e.admin.ID || l[0].Metadata["mapping_id"] != id {
		t.Fatalf("grant audit after create = %+v", l)
	}

	// Editing the remote users edits the grant.
	e.expect(e.do(http.MethodPut, path+"/"+id, e.adminKey, map[string]any{"group": "web",
		"grant": map[string]any{"machine_tags": map[string]string{"env": "prod"}, "access_type": "ssh", "remote_users": []string{"www", "deploy"}}}), http.StatusOK)
	if g := grantsOf(t, e, e.alice.ID, e.machine.ID); !slices.Equal(g["ssh"], []string{"deploy", "www"}) {
		t.Fatalf("grants after update = %v", g)
	}

	// A machine tagged later is picked up at the next sync.
	m2 := common.NewMachine("web-02", "10.0.0.2", 22, map[string]string{"env": "prod"})
	if err := e.store.CreateMachine(ctx, m2); err != nil {
		t.Fatal(err)
	}
	if got, _ := signIn(t, e, idp, map[string]any{"preferred_username": "alice", "groups": []string{"web"}}); got != "" {
		t.Fatalf("sign-in refused: %q", got)
	}
	if g := grantsOf(t, e, e.alice.ID, m2.ID); len(g["ssh"]) != 2 {
		t.Fatalf("grants on the new machine = %v", g)
	}

	// Deleting the mapping takes its access away at once.
	e.expect(e.do(http.MethodDelete, path+"/"+id, e.adminKey, nil), http.StatusNoContent)
	if g := grantsOf(t, e, e.alice.ID, e.machine.ID); len(g) != 0 {
		t.Fatalf("grants after delete = %v", g)
	}
	if g := grantsOf(t, e, e.alice.ID, m2.ID); len(g) != 0 {
		t.Fatalf("grants on web-02 after delete = %v", g)
	}
	if l := e.auditLogsFor("idp.grant.revoke"); len(l) != 2 || l[0].Metadata["trigger"] != "idp.mapping.delete" {
		t.Fatalf("revoke audit after delete = %+v", l)
	}
}

// An account made by single sign-on has no primary SSH key. Keys it enrolls
// must work everywhere a key works: osh login, the gateway and the CA.
func TestIdP_ProvisionedUserUsesSSHKeysAndCertificates(t *testing.T) {
	idp := newFakeIdP(t)
	e := provisionEnv(t, idp, common.OIDCProvisionConfig{AllowedGroups: []string{"staff"}})
	authority := e.enableTestCA()
	ctx := context.Background()

	got, token := signIn(t, e, idp, map[string]any{"preferred_username": "frank", "groups": []string{"staff"}})
	if got != "" {
		t.Fatalf("sign-in refused: %q", got)
	}
	signer := genSigner(t)
	pubLine := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(signer.PublicKey())))
	e.expect(e.do(http.MethodPost, "/api/v1/ssh-keys", "", map[string]any{"name": "laptop", "public_key": pubLine},
		"X-Session-Token", token), http.StatusCreated)

	frank, err := e.store.GetUserByUsername(ctx, "frank")
	if err != nil {
		t.Fatal(err)
	}
	// The gateway's key check.
	if u, err := e.srv.authService.AuthenticateUser(ctx, "frank+deploy%web-01", signer.PublicKey()); err != nil || u.ID != frank.ID {
		t.Fatalf("gateway key auth = %v, %v", u, err)
	}
	// osh login.
	r := e.keyLogin("frank", signer, pubLine, "")
	e.expect(r, http.StatusOK)
	apiKey := r.obj(t)["api_key"].(string)
	e.expect(e.keyLogin("frank", genSigner(t), pubLine, ""), http.StatusUnauthorized)
	for _, path := range []string{"/api/v1/public/login", "/api/v1/public/login/token"} {
		e.expect(e.signedLogin(path, "frank", signer, pubLine, ""), http.StatusOK)
	}

	// A certificate for the enrolled key names frank, as for any user.
	cr := e.do(http.MethodPost, "/api/v1/ssh-cert", apiKey, map[string]any{"public_key": pubLine})
	e.expect(cr, http.StatusOK)
	pub, _, _, _, err := ssh.ParseAuthorizedKey([]byte(cr.obj(t)["certificate"].(string)))
	if err != nil {
		t.Fatal(err)
	}
	cert, ok := pub.(*ssh.Certificate)
	if !ok || cert.KeyId != "frank" || !slices.Equal(cert.ValidPrincipals, []string{"frank"}) {
		t.Fatalf("certificate = %+v", pub)
	}
	if err := authority.CertChecker().CheckCert("frank", cert); err != nil {
		t.Fatalf("gateway would refuse the certificate: %v", err)
	}
}

// failingIdPStore passes everything to the live store except the methods
// named in fail.
type failingIdPStore struct {
	database.Store
	fail map[string]bool
}

var errIdPStore = errors.New("store down")

func (f *failingIdPStore) ListIdPGroupMappings(ctx context.Context) ([]*common.IdPGroupMapping, error) {
	if f.fail["ListIdPGroupMappings"] {
		return nil, errIdPStore
	}
	return f.Store.ListIdPGroupMappings(ctx)
}

func (f *failingIdPStore) ListIdPMappedGrants(ctx context.Context, userID string) ([]*common.IdPMappedGrant, error) {
	if f.fail["ListIdPMappedGrants"] {
		return nil, errIdPStore
	}
	return f.Store.ListIdPMappedGrants(ctx, userID)
}

func TestIdP_FailedSyncsAreReportedAndRetried(t *testing.T) {
	idp := newFakeIdP(t)
	e := oidcEnv(t, idp, nil)
	ctx := context.Background()
	const path = "/api/v1/admin/idp-group-mappings"
	fs := &failingIdPStore{Store: e.store, fail: map[string]bool{}}
	e.srv.store = fs

	// A sign-in whose group sync fails is refused.
	fs.fail["ListIdPGroupMappings"] = true
	if got, _ := signIn(t, e, idp, map[string]any{"preferred_username": "alice", "groups": []string{"web"}}); got != ssoErrUnavailable {
		t.Fatalf("sign-in with a failing sync: sso_error = %q", got)
	}
	delete(fs.fail, "ListIdPGroupMappings")
	if got, _ := signIn(t, e, idp, map[string]any{"preferred_username": "alice", "groups": []string{"web"}}); got != "" {
		t.Fatalf("sign-in refused: %q", got)
	}

	// A mapping that cannot be applied is still saved, and says so.
	fs.fail["ListIdPMappedGrants"] = true
	body := map[string]any{"group": "web", "grant": map[string]any{"machine_id": e.machine.ID, "access_type": "ssh", "remote_users": []string{"www"}}}
	r := e.do(http.MethodPost, path, e.adminKey, body)
	if r.code != http.StatusInternalServerError || !strings.Contains(string(r.body), "saved but could not be applied") {
		t.Fatalf("create with a failing sync = %d %s", r.code, r.body)
	}
	saved, err := e.store.ListIdPGroupMappings(ctx)
	if err != nil || len(saved) != 1 {
		t.Fatalf("mapping not saved: %v %v", saved, err)
	}
	id := saved[0].ID
	if r := e.do(http.MethodPut, path+"/"+id, e.adminKey, body); r.code != http.StatusInternalServerError {
		t.Fatalf("update with a failing sync = %d %s", r.code, r.body)
	}

	// The next sign-in applies it.
	delete(fs.fail, "ListIdPMappedGrants")
	if got, _ := signIn(t, e, idp, map[string]any{"preferred_username": "alice", "groups": []string{"web"}}); got != "" {
		t.Fatalf("sign-in refused: %q", got)
	}
	if g := grantsOf(t, e, e.alice.ID, e.machine.ID); !slices.Equal(g["ssh"], []string{"www"}) {
		t.Fatalf("grants after retry = %v", g)
	}

	// A delete that cannot take the access away keeps the mapping.
	fs.fail["ListIdPMappedGrants"] = true
	if r := e.do(http.MethodDelete, path+"/"+id, e.adminKey, nil); r.code != http.StatusInternalServerError {
		t.Fatalf("delete with a failing sync = %d %s", r.code, r.body)
	}
	if _, err := e.store.GetIdPGroupMapping(ctx, id); err != nil {
		t.Fatalf("mapping gone after a failed delete: %v", err)
	}
	if g := grantsOf(t, e, e.alice.ID, e.machine.ID); len(g["ssh"]) == 0 {
		t.Fatal("grant gone while its mapping stayed")
	}
	delete(fs.fail, "ListIdPMappedGrants")
	e.expect(e.do(http.MethodDelete, path+"/"+id, e.adminKey, nil), http.StatusNoContent)
	if g := grantsOf(t, e, e.alice.ID, e.machine.ID); len(g) != 0 {
		t.Fatalf("grants after delete = %v", g)
	}
}
