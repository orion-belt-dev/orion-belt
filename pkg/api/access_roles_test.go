package api

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/orion-belt-dev/orion-belt/pkg/common"
)

const rolesPath = "/api/v1/admin/access-roles"

func (e *env) createRole(body map[string]any) common.AccessRole {
	e.t.Helper()
	r := e.do(http.MethodPost, rolesPath, e.adminKey, body)
	e.expect(r, http.StatusCreated)
	var out common.AccessRole
	r.json(e.t, &out)
	return out
}

func (e *env) assignRole(roleID, userID string) {
	e.t.Helper()
	e.expect(e.do(http.MethodPut, rolesPath+"/"+roleID+"/members/"+userID, e.adminKey, nil), http.StatusOK)
}

func TestAccessRolesCRUDIsAdminOnlyAndValidated(t *testing.T) {
	e := newEnv(t, nil)
	body := map[string]any{"name": " dba ", "description": "database admins",
		"grants": []map[string]any{{"machine_tags": map[string]string{"env": "prod"}, "access_type": "ssh", "remote_users": []string{"postgres"}}}}

	e.expect(e.do(http.MethodPost, rolesPath, e.operatorKey, body), http.StatusForbidden)
	e.expect(e.do(http.MethodPost, rolesPath, e.adminKey, `{`), http.StatusBadRequest)
	for name, bad := range map[string]map[string]any{
		"no grants":       {"name": "x", "grants": []any{}},
		"no name":         {"grants": body["grants"]},
		"unknown machine": {"name": "x", "grants": []map[string]any{{"machine_id": "nope", "access_type": "ssh", "remote_users": []string{"root"}}}},
		"no target":       {"name": "x", "grants": []map[string]any{{"access_type": "ssh", "remote_users": []string{"root"}}}},
	} {
		if r := e.do(http.MethodPost, rolesPath, e.adminKey, bad); r.code != http.StatusBadRequest {
			t.Errorf("%s: %d %s", name, r.code, r.body)
		}
	}
	role := e.createRole(body)
	if role.Name != "dba" || len(role.Grants) != 1 || role.CreatedBy != e.admin.ID {
		t.Fatalf("created = %+v", role)
	}
	e.expect(e.do(http.MethodPost, rolesPath, e.adminKey, body), http.StatusConflict)

	r := e.do(http.MethodGet, rolesPath, e.operatorKey, nil)
	e.expect(r, http.StatusOK)
	var roles []common.AccessRole
	r.json(t, &roles)
	if len(roles) != 1 || roles[0].ID != role.ID {
		t.Errorf("list = %s", r.body)
	}
	e.expect(e.do(http.MethodGet, rolesPath, e.aliceKey, nil), http.StatusForbidden)
	e.expect(e.do(http.MethodGet, rolesPath+"/"+role.ID, e.operatorKey, nil), http.StatusOK)
	e.expect(e.do(http.MethodGet, rolesPath+"/missing", e.operatorKey, nil), http.StatusNotFound)

	e.expect(e.do(http.MethodPut, rolesPath+"/"+role.ID, e.operatorKey, body), http.StatusForbidden)
	e.expect(e.do(http.MethodPut, rolesPath+"/missing", e.adminKey, body), http.StatusNotFound)
	e.expect(e.do(http.MethodPut, rolesPath+"/"+role.ID, e.adminKey, `{`), http.StatusBadRequest)
	e.expect(e.do(http.MethodPut, rolesPath+"/"+role.ID, e.adminKey, map[string]any{"name": "dba"}), http.StatusBadRequest)
	e.expect(e.do(http.MethodPut, rolesPath+"/"+role.ID+"/members/"+e.alice.ID, e.operatorKey, nil), http.StatusForbidden)
	e.expect(e.do(http.MethodPut, rolesPath+"/missing/members/"+e.alice.ID, e.adminKey, nil), http.StatusNotFound)
	e.expect(e.do(http.MethodPut, rolesPath+"/"+role.ID+"/members/missing", e.adminKey, nil), http.StatusNotFound)
	e.expect(e.do(http.MethodDelete, rolesPath+"/"+role.ID+"/members/"+e.alice.ID, e.operatorKey, nil), http.StatusForbidden)
	e.expect(e.do(http.MethodDelete, rolesPath+"/"+role.ID+"/members/"+e.alice.ID, e.adminKey, nil), http.StatusNotFound)
	e.expect(e.do(http.MethodDelete, rolesPath+"/"+role.ID, e.operatorKey, nil), http.StatusForbidden)
	e.expect(e.do(http.MethodDelete, rolesPath+"/missing", e.adminKey, nil), http.StatusNotFound)
	e.expect(e.do(http.MethodDelete, rolesPath+"/"+role.ID, e.adminKey, nil), http.StatusOK)
	for _, a := range []string{"access_role.create", "access_role.delete"} {
		if !e.audited(a) {
			t.Errorf("%s not audited", a)
		}
	}
}

// Assigning a role creates ordinary, linked grants that the access check
// honours; changing or unassigning it adjusts or revokes them, and a grant
// made by hand is never touched.
func TestAccessRoleResolvesToGrants(t *testing.T) {
	e := newEnv(t, nil)
	ctx := context.Background()
	db := e.taggedMachine("db-01", common.SensitivityMedium)
	db.Tags["env"] = "prod"
	if err := e.store.UpdateMachine(ctx, db); err != nil {
		t.Fatal(err)
	}
	// Bob's grant on web-01 is made by hand and must outlive the role.
	e.grant(e.bob, "root")

	role := e.createRole(map[string]any{"name": "dba", "grants": []map[string]any{
		{"machine_tags": map[string]string{"env": "prod"}, "access_type": "ssh", "remote_users": []string{"postgres"}},
	}})
	e.assignRole(role.ID, e.alice.ID)
	e.assignRole(role.ID, e.bob.ID)

	for _, m := range []*common.Machine{e.machine, db} {
		if err := e.srv.authService.CheckPermissionWithRemoteUser(ctx, e.alice.ID, m.ID, "ssh", "postgres"); err != nil {
			t.Errorf("alice on %s: %v", m.Name, err)
		}
	}
	if err := e.srv.authService.CheckPermissionWithRemoteUser(ctx, e.alice.ID, db.ID, "ssh", "root"); err == nil {
		t.Error("the role gave a login it does not list")
	}
	if g := grantsOf(t, e, e.bob.ID, e.machine.ID); !slices.Equal(g["ssh"], []string{"root"}) {
		t.Errorf("hand grant changed: %v", g)
	}
	if l := e.auditLogsFor("access_role.grant.add"); len(l) != 3 {
		t.Errorf("grant.add entries = %d, want 3 (alice x2, bob on db-01)", len(l))
	}

	// A new machine with the tag is covered at once.
	r := e.do(http.MethodPost, "/api/v1/admin/machines", e.adminKey, map[string]any{
		"name": "db-02", "hostname": "10.0.0.9", "port": 22, "tags": map[string]string{"env": "prod"}})
	e.expect(r, http.StatusCreated)
	db2 := r.obj(t)["id"].(string)
	if g := grantsOf(t, e, e.alice.ID, db2); !slices.Equal(g["ssh"], []string{"postgres"}) {
		t.Errorf("new tagged machine not covered: %v", g)
	}

	// Editing the role changes the grants it made.
	e.expect(e.do(http.MethodPut, rolesPath+"/"+role.ID, e.adminKey, map[string]any{"name": "dba", "grants": []map[string]any{
		{"machine_id": db.ID, "access_type": "ssh", "remote_users": []string{"postgres", "dba"}},
	}}), http.StatusOK)
	if g := grantsOf(t, e, e.alice.ID, db.ID); !slices.Equal(g["ssh"], []string{"dba", "postgres"}) {
		t.Errorf("after edit, db-01 = %v", g)
	}
	if g := grantsOf(t, e, e.alice.ID, e.machine.ID); len(g) != 0 {
		t.Errorf("after edit, web-01 still granted: %v", g)
	}
	if g := grantsOf(t, e, e.bob.ID, e.machine.ID); !slices.Equal(g["ssh"], []string{"root"}) {
		t.Errorf("hand grant revoked by a role edit: %v", g)
	}

	// Unassigning takes the role's grants away.
	r = e.do(http.MethodDelete, rolesPath+"/"+role.ID+"/members/"+e.alice.ID, e.adminKey, nil)
	e.expect(r, http.StatusOK)
	if g := grantsOf(t, e, e.alice.ID, db.ID); len(g) != 0 {
		t.Errorf("after unassign = %v", g)
	}
	if l := e.auditLogsFor("access_role.grant.revoke"); len(l) == 0 || l[len(l)-1].Metadata["trigger"] == nil {
		t.Errorf("revoke audit = %+v", l)
	}

	// Deleting the role revokes what it still gives.
	e.expect(e.do(http.MethodDelete, rolesPath+"/"+role.ID, e.adminKey, nil), http.StatusOK)
	if g := grantsOf(t, e, e.bob.ID, db.ID); len(g) != 0 {
		t.Errorf("bob keeps db-01 after the role is deleted: %v", g)
	}
	if g := grantsOf(t, e, e.bob.ID, e.machine.ID); !slices.Equal(g["ssh"], []string{"root"}) {
		t.Errorf("hand grant revoked by a role delete: %v", g)
	}
	for _, a := range []string{"access_role.member.add", "access_role.member.remove", "access_role.update"} {
		if !e.audited(a) {
			t.Errorf("%s not audited", a)
		}
	}
}

// A role given by an IdP group follows the group, and a role revoke does not
// take away access an IdP mapping gives on the same machine.
func TestAccessRoleFromIdPGroup(t *testing.T) {
	idp := newFakeIdP(t)
	e := oidcEnv(t, idp, nil)
	ctx := context.Background()
	role := e.createRole(map[string]any{"name": "dba", "grants": []map[string]any{
		{"machine_id": e.machine.ID, "access_type": "ssh", "remote_users": []string{"postgres"}},
	}})
	const mappingsPath = "/api/v1/admin/idp-group-mappings"
	e.expect(e.do(http.MethodPost, mappingsPath, e.adminKey, map[string]any{"group": "dba", "access_role_id": "missing"}), http.StatusBadRequest)
	r := e.do(http.MethodPost, mappingsPath, e.adminKey, map[string]any{"group": "dba", "access_role_id": role.ID})
	e.expect(r, http.StatusCreated)
	mappingID := r.obj(t)["id"].(string)
	if r.obj(t)["access_role_id"] != role.ID {
		t.Fatalf("mapping = %s", r.body)
	}

	in := func(groups ...string) {
		t.Helper()
		if got, _ := signIn(t, e, idp, map[string]any{"preferred_username": "alice", "groups": groups}); got != "" {
			t.Fatalf("sign-in with %v refused: %q", groups, got)
		}
	}
	in("dba")
	if g := grantsOf(t, e, e.alice.ID, e.machine.ID); !slices.Equal(g["ssh"], []string{"postgres"}) {
		t.Fatalf("grants after joining dba = %v", g)
	}
	members, _ := e.store.ListUserAccessRoleMembers(ctx, e.alice.ID)
	if len(members) != 1 || members[0].Source != common.AccessRoleSourceIdP {
		t.Fatalf("members = %+v", members)
	}
	if !e.audited("idp.access_role.add") {
		t.Error("idp.access_role.add not audited")
	}

	// The mapping keeps the role from being deleted.
	r = e.do(http.MethodDelete, rolesPath+"/"+role.ID, e.adminKey, nil)
	if r.code != http.StatusConflict || !strings.Contains(r.obj(t)["error"].(string), `"dba" assigns this role`) {
		t.Errorf("delete in use = %d %s", r.code, r.body)
	}

	in()
	if g := grantsOf(t, e, e.alice.ID, e.machine.ID); len(g) != 0 {
		t.Fatalf("grants after leaving dba = %v", g)
	}
	if !e.audited("idp.access_role.remove") {
		t.Error("idp.access_role.remove not audited")
	}

	// An IdP mapping grant and a role grant on the same machine.
	e.expect(e.do(http.MethodPut, mappingsPath+"/"+mappingID, e.adminKey, map[string]any{"group": "dba",
		"grant": map[string]any{"machine_id": e.machine.ID, "access_type": "ssh", "remote_users": []string{"deploy"}}}), http.StatusOK)
	in("dba")
	e.assignRole(role.ID, e.alice.ID)
	if g := grantsOf(t, e, e.alice.ID, e.machine.ID); !slices.Equal(g["ssh"], []string{"deploy"}) {
		t.Fatalf("IdP grant replaced by the role: %v", g)
	}
	e.expect(e.do(http.MethodDelete, rolesPath+"/"+role.ID+"/members/"+e.alice.ID, e.adminKey, nil), http.StatusOK)
	if g := grantsOf(t, e, e.alice.ID, e.machine.ID); !slices.Equal(g["ssh"], []string{"deploy"}) {
		t.Fatalf("IdP grant lost when the role was unassigned: %v", g)
	}
}

// Unassigning a role whose grant the IdP sync deferred to restores the IdP
// grant at once.
func TestAccessRoleRevokeRestoresIdPGrant(t *testing.T) {
	idp := newFakeIdP(t)
	e := oidcEnv(t, idp, nil)
	role := e.createRole(map[string]any{"name": "dba", "grants": []map[string]any{
		{"machine_id": e.machine.ID, "access_type": "ssh", "remote_users": []string{"postgres"}},
	}})
	e.assignRole(role.ID, e.alice.ID)
	e.expect(e.do(http.MethodPost, "/api/v1/admin/idp-group-mappings", e.adminKey, map[string]any{"group": "ops",
		"grant": map[string]any{"machine_id": e.machine.ID, "access_type": "ssh", "remote_users": []string{"deploy"}}}), http.StatusCreated)
	if got, _ := signIn(t, e, idp, map[string]any{"preferred_username": "alice", "groups": []string{"ops"}}); got != "" {
		t.Fatalf("sign-in refused: %q", got)
	}
	// The role's grant came first; the IdP sync left it alone.
	if g := grantsOf(t, e, e.alice.ID, e.machine.ID); !slices.Equal(g["ssh"], []string{"postgres"}) {
		t.Fatalf("before unassign = %v", g)
	}
	e.expect(e.do(http.MethodDelete, rolesPath+"/"+role.ID+"/members/"+e.alice.ID, e.adminKey, nil), http.StatusOK)
	if g := grantsOf(t, e, e.alice.ID, e.machine.ID); !slices.Equal(g["ssh"], []string{"deploy"}) {
		t.Fatalf("IdP grant not restored after the role went: %v", g)
	}
}

// A role covers a machine once the hand grant it deferred to is revoked,
// and a revoked role grant stays revoked.
func TestAccessRoleAfterHandRevoke(t *testing.T) {
	e := newEnv(t, nil)
	e.grant(e.alice, "root")
	perms, _ := e.store.ListUserPermissions(context.Background(), e.alice.ID)
	if len(perms) != 1 {
		t.Fatalf("perms = %+v", perms)
	}
	hand := perms[0]
	role := e.createRole(map[string]any{"name": "dba", "grants": []map[string]any{
		{"machine_id": e.machine.ID, "access_type": "ssh", "remote_users": []string{"postgres"}},
	}})
	e.assignRole(role.ID, e.alice.ID)
	if g := grantsOf(t, e, e.alice.ID, e.machine.ID); !slices.Equal(g["ssh"], []string{"root"}) {
		t.Fatalf("role took over a hand grant: %v", g)
	}
	e.expect(e.do(http.MethodDelete, "/api/v1/admin/permissions/"+hand.ID, e.adminKey, nil), http.StatusOK)
	g := grantsOf(t, e, e.alice.ID, e.machine.ID)
	if !slices.Equal(g["ssh"], []string{"postgres"}) {
		t.Fatalf("role grant not created after the hand grant went: %v", g)
	}
	links, _ := e.store.ListAccessRoleGrants(context.Background(), e.alice.ID)
	if len(links) != 1 {
		t.Fatalf("links = %+v", links)
	}
	e.expect(e.do(http.MethodDelete, "/api/v1/admin/permissions/"+links[0].PermissionID, e.adminKey, nil), http.StatusOK)
	if g := grantsOf(t, e, e.alice.ID, e.machine.ID); len(g) != 0 {
		t.Fatalf("revoked role grant came back: %v", g)
	}
}
