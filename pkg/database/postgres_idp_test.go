package database

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/orion-belt-dev/orion-belt/pkg/common"
)

func TestIdPMethodsReportDriverFailure(t *testing.T) {
	pg := closedStore(t)
	ctx := context.Background()
	m := &common.IdPGroupMapping{ID: "x", Group: "g", Role: common.RoleUser}
	calls := map[string]func() error{
		"ListIdPGroupMappings":  func() error { _, err := pg.ListIdPGroupMappings(ctx); return err },
		"GetIdPGroupMapping":    func() error { _, err := pg.GetIdPGroupMapping(ctx, "x"); return err },
		"CreateIdPGroupMapping": func() error { return pg.CreateIdPGroupMapping(ctx, m) },
		"UpdateIdPGroupMapping": func() error { return pg.UpdateIdPGroupMapping(ctx, m) },
		"DeleteIdPGroupMapping": func() error { return pg.DeleteIdPGroupMapping(ctx, "x") },
		"ListIdPMappedGrants":   func() error { _, err := pg.ListIdPMappedGrants(ctx, "x"); return err },
		"LinkIdPMappedGrant":    func() error { return pg.LinkIdPMappedGrant(ctx, "p", "m") },
		"UnlinkIdPMappedGrant":  func() error { return pg.UnlinkIdPMappedGrant(ctx, "p", "m") },
		"GetIdPUserSync":        func() error { _, err := pg.GetIdPUserSync(ctx, "x"); return err },
		"PutIdPUserSync":        func() error { return pg.PutIdPUserSync(ctx, &common.IdPUserSync{UserID: "x"}) },
		"ListIdPUserSyncs":      func() error { _, err := pg.ListIdPUserSyncs(ctx); return err },
	}
	for name, call := range calls {
		if err := call(); err == nil {
			t.Errorf("%s: no error from a closed store", name)
		}
	}
}

func TestIdPStore(t *testing.T) {
	pg := openTestPostgres(t)
	ctx := context.Background()
	admin := common.NewUser("admin", "admin@example.com", "", true)
	alice := common.NewUser("alice", "alice@example.com", "", false)
	for _, u := range []*common.User{admin, alice} {
		if err := pg.CreateUser(ctx, u); err != nil {
			t.Fatal(err)
		}
	}
	machine := common.NewMachine("web-01", "10.0.0.1", 22, nil)
	if err := pg.CreateMachine(ctx, machine); err != nil {
		t.Fatal(err)
	}

	// Mappings.
	roleOnly := &common.IdPGroupMapping{Group: "auditors", Role: common.RoleAuditor, CreatedBy: admin.ID}
	withGrant := &common.IdPGroupMapping{Group: "dba", Grant: &common.IdPGrant{
		MachineTags: map[string]string{"env": "prod"}, AccessType: common.AccessTypeSSH, RemoteUsers: []string{"postgres"}}}
	for _, m := range []*common.IdPGroupMapping{withGrant, roleOnly} {
		if err := pg.CreateIdPGroupMapping(ctx, m); err != nil || m.ID == "" || m.CreatedAt.IsZero() {
			t.Fatalf("create %+v: %v", m, err)
		}
	}
	list, err := pg.ListIdPGroupMappings(ctx)
	if err != nil || len(list) != 2 || list[0].Group != "auditors" || list[0].Grant != nil || list[0].CreatedBy != admin.ID ||
		list[1].Grant == nil || list[1].Grant.MachineTags["env"] != "prod" || list[1].CreatedBy != "" {
		t.Fatalf("list = %+v, %v", list, err)
	}
	roleOnly.Role = common.RoleOperator
	roleOnly.Grant = &common.IdPGrant{MachineID: machine.ID, AccessType: common.AccessTypeRDP}
	if err := pg.UpdateIdPGroupMapping(ctx, roleOnly); err != nil {
		t.Fatal(err)
	}
	got, err := pg.GetIdPGroupMapping(ctx, roleOnly.ID)
	if err != nil || got.Role != common.RoleOperator || got.Grant == nil || got.Grant.MachineID != machine.ID {
		t.Fatalf("updated = %+v, %v", got, err)
	}
	if _, err := pg.GetIdPGroupMapping(ctx, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing mapping: %v", err)
	}
	if err := pg.UpdateIdPGroupMapping(ctx, &common.IdPGroupMapping{ID: "missing"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("update missing: %v", err)
	}

	// Links follow the grant and the mapping.
	perm := common.NewPermission(alice.ID, machine.ID, common.AccessTypeSSH, []string{"postgres"}, "", nil)
	if err := pg.CreatePermission(ctx, perm); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if err := pg.LinkIdPMappedGrant(ctx, perm.ID, withGrant.ID); err != nil {
			t.Fatalf("link %d: %v", i, err)
		}
	}
	if err := pg.LinkIdPMappedGrant(ctx, perm.ID, roleOnly.ID); err != nil {
		t.Fatal(err)
	}
	links, err := pg.ListIdPMappedGrants(ctx, alice.ID)
	if err != nil || len(links) != 2 || links[0].MachineID != machine.ID || !slices.Equal(links[0].RemoteUsers, []string{"postgres"}) {
		t.Fatalf("links = %+v, %v", links, err)
	}
	if err := pg.UnlinkIdPMappedGrant(ctx, perm.ID, roleOnly.ID); err != nil {
		t.Fatal(err)
	}
	if err := pg.DeleteIdPGroupMapping(ctx, roleOnly.ID); err != nil {
		t.Fatal(err)
	}
	if err := pg.DeleteIdPGroupMapping(ctx, roleOnly.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("second delete: %v", err)
	}
	if links, _ := pg.ListIdPMappedGrants(ctx, alice.ID); len(links) != 1 || links[0].MappingID != withGrant.ID {
		t.Fatalf("links after unlink = %+v", links)
	}
	if err := pg.DeletePermission(ctx, perm.ID); err != nil {
		t.Fatal(err)
	}
	if links, _ := pg.ListIdPMappedGrants(ctx, alice.ID); len(links) != 0 {
		t.Fatalf("links outlived their grant: %+v", links)
	}

	// Sync records.
	if _, err := pg.GetIdPUserSync(ctx, alice.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unsynced user: %v", err)
	}
	if err := pg.PutIdPUserSync(ctx, &common.IdPUserSync{UserID: alice.ID, SyncedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if err := pg.PutIdPUserSync(ctx, &common.IdPUserSync{UserID: alice.ID, Groups: []string{"dba"}, MappedRole: "operator", SyncedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	rec, err := pg.GetIdPUserSync(ctx, alice.ID)
	if err != nil || !slices.Equal(rec.Groups, []string{"dba"}) || rec.MappedRole != "operator" {
		t.Fatalf("sync = %+v, %v", rec, err)
	}
	if all, err := pg.ListIdPUserSyncs(ctx); err != nil || len(all) != 1 || all[0].UserID != alice.ID {
		t.Fatalf("syncs = %+v, %v", all, err)
	}
	if err := pg.DeleteUser(ctx, alice.ID); err != nil {
		t.Fatal(err)
	}
	if all, _ := pg.ListIdPUserSyncs(ctx); len(all) != 0 {
		t.Fatalf("sync record outlived its user: %+v", all)
	}
}
