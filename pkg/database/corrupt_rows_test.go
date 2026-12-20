package database

import (
	"strings"
	"testing"

	"github.com/orion-belt-dev/orion-belt/pkg/common"
)

// Rows edited outside the server (a restore, a hand fix) can hold JSON of
// the wrong shape. Reads must report which row, not return half a value.
func TestCorruptJSONRowsAreReported(t *testing.T) {
	f := newFixture(t)

	role := &common.AccessRole{Name: "dba", Grants: []common.IdPGrant{{MachineID: f.machine.ID, AccessType: "ssh", RemoteUsers: []string{"root"}}}}
	if err := f.pg.CreateAccessRole(f.ctx, role); err != nil {
		t.Fatal(err)
	}
	// A null grants column reads as no grants.
	if _, err := f.pg.db.ExecContext(f.ctx, `UPDATE access_roles SET grants='null'::jsonb WHERE id=$1`, role.ID); err != nil {
		t.Fatal(err)
	}
	if got, err := f.pg.GetAccessRole(f.ctx, role.ID); err != nil || got.Grants == nil || len(got.Grants) != 0 {
		t.Fatalf("null grants = %+v, %v", got, err)
	}
	if _, err := f.pg.db.ExecContext(f.ctx, `UPDATE access_roles SET grants='"x"'::jsonb WHERE id=$1`, role.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.pg.GetAccessRole(f.ctx, role.ID); err == nil || !strings.Contains(err.Error(), role.ID) {
		t.Errorf("get corrupt role: %v", err)
	}
	if _, err := f.pg.ListAccessRoles(f.ctx); err == nil {
		t.Error("list with a corrupt role succeeded")
	}

	rule := &common.CommandRule{Name: "r", MachineTags: map[string]string{"env": "prod"}, Allow: []string{"uptime"}}
	if err := f.pg.CreateCommandRule(f.ctx, rule); err != nil {
		t.Fatal(err)
	}
	if _, err := f.pg.db.ExecContext(f.ctx, `UPDATE command_rules SET machine_tags='[1]'::jsonb WHERE id=$1`, rule.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.pg.ListCommandRules(f.ctx); err == nil || !strings.Contains(err.Error(), rule.ID) {
		t.Errorf("list corrupt rules: %v", err)
	}

	m := &common.IdPGroupMapping{Group: "ops", Role: common.RoleOperator}
	if err := f.pg.CreateIdPGroupMapping(f.ctx, m); err != nil {
		t.Fatal(err)
	}
	if _, err := f.pg.db.ExecContext(f.ctx, `UPDATE idp_group_mappings SET grant_spec='"x"'::jsonb WHERE id=$1`, m.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.pg.ListIdPGroupMappings(f.ctx); err == nil || !strings.Contains(err.Error(), m.ID) {
		t.Errorf("list corrupt mappings: %v", err)
	}
}
