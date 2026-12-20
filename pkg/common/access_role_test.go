package common

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

func TestAccessRoleNormalize(t *testing.T) {
	r := &AccessRole{
		Name: "  dba ", Description: " db admins ",
		Grants: []IdPGrant{{MachineID: " m1 ", AccessType: " ssh ", RemoteUsers: []string{" postgres ", "", "postgres"}, MachineTags: map[string]string{}}},
	}
	r.Normalize()
	g := r.Grants[0]
	if r.Name != "dba" || r.Description != "db admins" || g.MachineID != "m1" || g.AccessType != "ssh" || g.MachineTags != nil {
		t.Fatalf("normalized = %+v", r)
	}
	if !slices.Equal(g.RemoteUsers, []string{"postgres"}) {
		t.Errorf("remote users = %v", g.RemoteUsers)
	}
	empty := &AccessRole{Name: "x"}
	empty.Normalize()
	if empty.Grants == nil {
		t.Error("nil grants not made empty")
	}
}

func TestAccessRoleValidate(t *testing.T) {
	ok := func(string, []string) error { return nil }
	grant := IdPGrant{MachineTags: map[string]string{"role": "db"}, AccessType: AccessTypeSSH, RemoteUsers: []string{"postgres"}}
	many := make([]IdPGrant, MaxAccessRoleGrants+1)
	for i := range many {
		many[i] = grant
	}
	cases := []struct {
		name string
		role AccessRole
		want string
	}{
		{"no name", AccessRole{Grants: []IdPGrant{grant}}, "name is required"},
		{"long name", AccessRole{Name: strings.Repeat("n", MaxAccessRoleName+1), Grants: []IdPGrant{grant}}, "name is required"},
		{"control char", AccessRole{Name: "a\x07b", Grants: []IdPGrant{grant}}, "control characters"},
		{"long description", AccessRole{Name: "a", Description: strings.Repeat("d", MaxAccessRoleDescription+1), Grants: []IdPGrant{grant}}, "description"},
		{"no grants", AccessRole{Name: "a"}, "at least one grant"},
		{"too many grants", AccessRole{Name: "a", Grants: many}, "at most"},
		{"no target", AccessRole{Name: "a", Grants: []IdPGrant{{AccessType: AccessTypeSSH, RemoteUsers: []string{"root"}}}}, "grant 1: machine_id or machine_tags"},
	}
	for _, tc := range cases {
		if err := tc.role.Validate(ok); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want %q", tc.name, err, tc.want)
		}
	}
	boom := errors.New("bad scope")
	r := AccessRole{Name: "a", Grants: []IdPGrant{grant}}
	if err := r.Validate(func(string, []string) error { return boom }); !errors.Is(err, boom) {
		t.Errorf("target check error = %v", err)
	}
	if err := r.Validate(ok); err != nil {
		t.Errorf("valid role: %v", err)
	}
}
