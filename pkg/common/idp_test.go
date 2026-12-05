package common

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

func TestIdPGroupMapping_Validate(t *testing.T) {
	ok := []IdPGroupMapping{
		{Group: "admins", Role: RoleAdmin},
		{Group: "dba", Grant: &IdPGrant{MachineID: "m1", AccessType: AccessTypeSSH, RemoteUsers: []string{"postgres"}}},
		{Group: "desk", Role: RoleUser, Grant: &IdPGrant{MachineTags: map[string]string{"env": "prod"}, AccessType: AccessTypeRDP}},
	}
	for i := range ok {
		if err := ok[i].Validate(nil); err != nil {
			t.Errorf("%+v: %v", ok[i], err)
		}
	}
	bad := map[string]IdPGroupMapping{
		"no group":         {Role: RoleUser},
		"long group":       {Group: strings.Repeat("g", MaxIdPGroupLength+1), Role: RoleUser},
		"control in group": {Group: "a\nb", Role: RoleUser},
		"unknown role":     {Group: "g", Role: "root"},
		"nothing given":    {Group: "g"},
		"no selector":      {Group: "g", Grant: &IdPGrant{AccessType: AccessTypeSSH}},
		"bad access type":  {Group: "g", Grant: &IdPGrant{MachineID: "m1", AccessType: "telnet"}},
		"users on rdp":     {Group: "g", Grant: &IdPGrant{MachineID: "m1", AccessType: AccessTypeRDP, RemoteUsers: []string{"x"}}},
	}
	for name, m := range bad {
		if err := m.Validate(nil); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	m := IdPGroupMapping{Group: "g", Grant: &IdPGrant{MachineID: "m1", AccessType: AccessTypeSSH}}
	if err := m.Validate(func(string, []string) error { return errors.New("needs users") }); err == nil || !strings.Contains(err.Error(), "grant: needs users") {
		t.Errorf("server rules not applied: %v", err)
	}
}

func TestIdPGroupMapping_Normalize(t *testing.T) {
	m := IdPGroupMapping{Group: " ops ", Role: " user ", Grant: &IdPGrant{
		MachineID: " m1 ", AccessType: " ssh ", RemoteUsers: []string{" root", "root", "", "deploy "},
	}}
	m.Normalize()
	if m.Group != "ops" || m.Role != "user" || m.Grant.MachineID != "m1" || m.Grant.AccessType != "ssh" ||
		!slices.Equal(m.Grant.RemoteUsers, []string{"root", "deploy"}) {
		t.Fatalf("normalized = %+v %+v", m, m.Grant)
	}
}

func TestIdPGrant_Matches(t *testing.T) {
	m := &Machine{ID: "m1", Tags: map[string]string{"env": "prod", "team": "db"}}
	cases := []struct {
		g    IdPGrant
		want bool
	}{
		{IdPGrant{MachineID: "m1"}, true},
		{IdPGrant{MachineID: "m2"}, false},
		{IdPGrant{MachineTags: map[string]string{"env": "prod"}}, true},
		{IdPGrant{MachineTags: map[string]string{"env": "prod", "team": "db"}}, true},
		{IdPGrant{MachineTags: map[string]string{"env": "prod", "team": "web"}}, false},
		{IdPGrant{MachineTags: map[string]string{"region": ""}}, false},
		{IdPGrant{}, false},
	}
	for _, tc := range cases {
		if got := tc.g.Matches(m); got != tc.want {
			t.Errorf("%+v.Matches = %v", tc.g, got)
		}
	}
}

func TestIdPGroupsFromClaim(t *testing.T) {
	if got := IdPGroupsFromClaim([]any{"b", " a ", "b", "", 7, strings.Repeat("x", MaxIdPGroupLength+1)}); !slices.Equal(got, []string{"a", "b"}) {
		t.Errorf("list claim = %v", got)
	}
	if got := IdPGroupsFromClaim("solo"); !slices.Equal(got, []string{"solo"}) {
		t.Errorf("string claim = %v", got)
	}
	if got := IdPGroupsFromClaim([]string{"z", "y"}); !slices.Equal(got, []string{"y", "z"}) {
		t.Errorf("[]string claim = %v", got)
	}
	if got := IdPGroupsFromClaim(nil); len(got) != 0 {
		t.Errorf("missing claim = %v", got)
	}
	many := make([]any, MaxIdPGroups+10)
	for i := range many {
		many[i] = strings.Repeat("g", 1+i%200) + string(rune('a'+i/200))
	}
	if got := IdPGroupsFromClaim(many); len(got) != MaxIdPGroups {
		t.Errorf("capped claim has %d groups", len(got))
	}
}

func TestRoleRank(t *testing.T) {
	if !(RoleRank(RoleAdmin) > RoleRank(RoleOperator) && RoleRank(RoleOperator) > RoleRank(RoleAuditor) &&
		RoleRank(RoleAuditor) > RoleRank(RoleUser) && RoleRank(RoleUser) > RoleRank("")) {
		t.Fatal("role order wrong")
	}
}
