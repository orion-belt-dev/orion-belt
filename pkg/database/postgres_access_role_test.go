package database

import (
	"errors"
	"testing"

	"github.com/orion-belt-dev/orion-belt/pkg/common"
)

func TestAccessRolesCRUDMembersAndLinks(t *testing.T) {
	f := newFixture(t)
	role := &common.AccessRole{
		Name: "dba", Description: "database admins", CreatedBy: f.admin.ID,
		Grants: []common.IdPGrant{{MachineTags: map[string]string{"env": "prod"}, AccessType: "ssh", RemoteUsers: []string{"postgres"}}},
	}
	if err := f.pg.CreateAccessRole(f.ctx, role); err != nil {
		t.Fatal(err)
	}
	if err := f.pg.CreateAccessRole(f.ctx, &common.AccessRole{Name: "dba"}); !errors.Is(err, ErrAlreadyExists) {
		t.Errorf("duplicate name = %v", err)
	}
	got, err := f.pg.GetAccessRole(f.ctx, role.ID)
	if err != nil || got.Name != "dba" || got.Grants[0].MachineTags["env"] != "prod" || got.CreatedBy != f.admin.ID || len(got.Members) != 0 {
		t.Fatalf("get = %+v, %v", got, err)
	}

	for _, src := range []string{common.AccessRoleSourceDirect, common.AccessRoleSourceIdP, common.AccessRoleSourceDirect} {
		if err := f.pg.AddAccessRoleMember(f.ctx, &common.AccessRoleMember{RoleID: role.ID, UserID: f.alice.ID, Source: src, AssignedBy: f.admin.ID}); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.pg.AddAccessRoleMember(f.ctx, &common.AccessRoleMember{RoleID: "missing", UserID: f.alice.ID, Source: "direct"}); !errors.Is(err, ErrNotFound) {
		t.Errorf("member of a missing role = %v", err)
	}
	members, err := f.pg.ListUserAccessRoleMembers(f.ctx, f.alice.ID)
	if err != nil || len(members) != 2 || members[0].AssignedBy != f.admin.ID {
		t.Fatalf("members = %+v, %v", members, err)
	}
	if ids, _ := f.pg.ListAccessRoleUserIDs(f.ctx); len(ids) != 1 || ids[0] != f.alice.ID {
		t.Errorf("holders = %v", ids)
	}
	roles, err := f.pg.ListAccessRoles(f.ctx)
	if err != nil || len(roles) != 1 || len(roles[0].Members) != 2 {
		t.Fatalf("list = %+v, %v", roles, err)
	}

	perm := common.NewPermission(f.alice.ID, f.machine.ID, "ssh", []string{"postgres"}, "", nil)
	if err := f.pg.CreatePermission(f.ctx, perm); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if err := f.pg.LinkAccessRoleGrant(f.ctx, perm.ID, role.ID); err != nil {
			t.Fatal(err)
		}
	}
	links, err := f.pg.ListAccessRoleGrants(f.ctx, f.alice.ID)
	if err != nil || len(links) != 1 || links[0].MachineID != f.machine.ID || links[0].RemoteUsers[0] != "postgres" {
		t.Fatalf("links = %+v, %v", links, err)
	}
	if err := f.pg.UnlinkAccessRoleGrant(f.ctx, perm.ID, role.ID); err != nil {
		t.Fatal(err)
	}
	if links, _ := f.pg.ListAccessRoleGrants(f.ctx, f.alice.ID); len(links) != 0 {
		t.Errorf("links after unlink = %+v", links)
	}

	role.Name, role.Grants = "dba-prod", []common.IdPGrant{{MachineID: f.machine.ID, AccessType: "ssh", RemoteUsers: []string{"root"}}}
	if err := f.pg.UpdateAccessRole(f.ctx, role); err != nil {
		t.Fatal(err)
	}
	if got, _ := f.pg.GetAccessRole(f.ctx, role.ID); got.Name != "dba-prod" || got.Grants[0].MachineID != f.machine.ID {
		t.Errorf("after update = %+v", got)
	}
	if err := f.pg.UpdateAccessRole(f.ctx, &common.AccessRole{ID: "missing", Name: "x"}); !errors.Is(err, ErrNotFound) {
		t.Errorf("update missing = %v", err)
	}
	other := &common.AccessRole{Name: "other", Grants: []common.IdPGrant{}}
	if err := f.pg.CreateAccessRole(f.ctx, other); err != nil {
		t.Fatal(err)
	}
	other.Name = "dba-prod"
	if err := f.pg.UpdateAccessRole(f.ctx, other); !errors.Is(err, ErrAlreadyExists) {
		t.Errorf("rename onto an existing name = %v", err)
	}

	// A group mapping that gives the role keeps it from being deleted.
	m := &common.IdPGroupMapping{Group: "dbas", AccessRoleID: role.ID}
	if err := f.pg.CreateIdPGroupMapping(f.ctx, m); err != nil {
		t.Fatal(err)
	}
	if got, _ := f.pg.GetIdPGroupMapping(f.ctx, m.ID); got.AccessRoleID != role.ID {
		t.Errorf("mapping access role = %q", got.AccessRoleID)
	}
	if err := f.pg.DeleteAccessRole(f.ctx, role.ID); err == nil {
		t.Error("deleted a role a mapping still uses")
	}
	m.AccessRoleID, m.Role = "", "user"
	if err := f.pg.UpdateIdPGroupMapping(f.ctx, m); err != nil {
		t.Fatal(err)
	}

	if err := f.pg.RemoveAccessRoleMember(f.ctx, role.ID, f.alice.ID, common.AccessRoleSourceIdP); err != nil {
		t.Fatal(err)
	}
	if err := f.pg.RemoveAccessRoleMember(f.ctx, role.ID, f.alice.ID, common.AccessRoleSourceIdP); !errors.Is(err, ErrNotFound) {
		t.Errorf("remove twice = %v", err)
	}
	if err := f.pg.DeleteAccessRole(f.ctx, role.ID); err != nil {
		t.Fatal(err)
	}
	if err := f.pg.DeleteAccessRole(f.ctx, role.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("delete twice = %v", err)
	}
	if members, _ := f.pg.ListUserAccessRoleMembers(f.ctx, f.alice.ID); len(members) != 0 {
		t.Errorf("members after delete = %+v", members)
	}
	if _, err := f.pg.GetAccessRole(f.ctx, role.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("get deleted = %v", err)
	}
}
