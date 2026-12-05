package database

import (
	"context"
	"errors"
	"testing"

	"github.com/orion-belt-dev/orion-belt/pkg/common"
)

func TestTicketAndCapabilityMethodsReportDriverFailure(t *testing.T) {
	pg := closedStore(t)
	ctx := context.Background()
	d := &common.CapabilityDefinition{ID: "c1", Name: "x"}
	calls := map[string]func() error{
		"SetAccessRequestTicket":      func() error { _, err := pg.SetAccessRequestTicket(ctx, "x", "T-1"); return err },
		"GetTicketPolicy":             func() error { _, err := pg.GetTicketPolicy(ctx); return err },
		"UpsertTicketPolicy":          func() error { return pg.UpsertTicketPolicy(ctx, &common.TicketPolicy{}, "") },
		"CreateCapabilityDefinition":  func() error { return pg.CreateCapabilityDefinition(ctx, d, "") },
		"UpdateCapabilityDefinition":  func() error { return pg.UpdateCapabilityDefinition(ctx, d, 1, "") },
		"ArchiveCapabilityDefinition": func() error { _, err := pg.ArchiveCapabilityDefinition(ctx, "x", ""); return err },
		"GetCapabilityDefinition":     func() error { _, err := pg.GetCapabilityDefinition(ctx, "x"); return err },
		"ListCapabilityDefinitions":   func() error { _, err := pg.ListCapabilityDefinitions(ctx, true); return err },
		"ListCapabilityVersions":      func() error { _, err := pg.ListCapabilityVersions(ctx, "x"); return err },
		"GetCapabilityVersion":        func() error { _, err := pg.GetCapabilityVersion(ctx, "x", 1); return err },
	}
	for name, call := range calls {
		if err := call(); err == nil {
			t.Errorf("%s: no error from a closed store", name)
		}
	}
}

func TestTicketPolicyAndRequestTicket(t *testing.T) {
	pg := openTestPostgres(t)
	ctx := context.Background()

	if p, err := pg.GetTicketPolicy(ctx); err != nil || p != nil {
		t.Fatalf("unset policy = %v, %v", p, err)
	}
	admin := common.NewUser("admin", "admin@example.com", "", true)
	if err := pg.CreateUser(ctx, admin); err != nil {
		t.Fatal(err)
	}
	want := &common.TicketPolicy{Required: true, Pattern: `[A-Z]+-[0-9]+`, URLTemplate: "https://jira.example.com/browse/{ticket}"}
	if err := pg.UpsertTicketPolicy(ctx, want, admin.ID); err != nil {
		t.Fatal(err)
	}
	got, err := pg.GetTicketPolicy(ctx)
	if err != nil || !got.Required || got.Pattern != want.Pattern || got.URLTemplate != want.URLTemplate ||
		got.UpdatedBy != admin.ID || got.UpdatedAt.IsZero() {
		t.Fatalf("policy = %+v, %v", got, err)
	}

	m := common.NewMachine("web-01", "10.0.0.1", 22, nil)
	if err := pg.CreateMachine(ctx, m); err != nil {
		t.Fatal(err)
	}
	req := common.NewAccessRequest(admin.ID, m.ID, []string{"root"}, "deploy", 600)
	if err := pg.CreateAccessRequest(ctx, req); err != nil {
		t.Fatal(err)
	}
	if ok, err := pg.SetAccessRequestTicket(ctx, req.ID, "OPS-1"); !ok || err != nil {
		t.Fatalf("first ticket = %v, %v", ok, err)
	}
	if ok, err := pg.SetAccessRequestTicket(ctx, req.ID, "OPS-2"); ok || err != nil {
		t.Fatalf("second ticket replaced the first: %v, %v", ok, err)
	}
	if r, err := pg.GetAccessRequest(ctx, req.ID); err != nil || r.TicketRef != "OPS-1" {
		t.Fatalf("request = %+v, %v", r, err)
	}
}

func TestCapabilityDefinitionStore(t *testing.T) {
	pg := openTestPostgres(t)
	ctx := context.Background()
	admin := common.NewUser("admin", "admin@example.com", "", true)
	if err := pg.CreateUser(ctx, admin); err != nil {
		t.Fatal(err)
	}
	spec := common.CapabilitySpec{
		Targets: []common.CapabilityTarget{{
			MachineTags: map[string]string{"app": "payments"}, AccessType: "ssh",
			RemoteUsers: []string{"deploy"}, Commands: []string{"systemctl restart payments"},
		}},
		Relationships: []string{"grant"},
	}
	d := &common.CapabilityDefinition{Name: "Restart payments", Description: "after a push", CapabilitySpec: spec}
	if err := pg.CreateCapabilityDefinition(ctx, d, admin.ID); err != nil {
		t.Fatal(err)
	}
	if d.ID == "" || d.Version != 1 || d.CreatedBy != admin.ID {
		t.Fatalf("created = %+v", d)
	}
	dup := &common.CapabilityDefinition{Name: "restart PAYMENTS", CapabilitySpec: spec}
	if err := pg.CreateCapabilityDefinition(ctx, dup, admin.ID); !errors.Is(err, ErrCapabilityNameTaken) {
		t.Fatalf("duplicate name: %v", err)
	}

	got, err := pg.GetCapabilityDefinition(ctx, d.ID)
	if err != nil || got.Name != d.Name || len(got.Targets) != 1 || got.Targets[0].MachineTags["app"] != "payments" ||
		got.Relationships[0] != "grant" || got.ArchivedAt != nil {
		t.Fatalf("get = %+v, %v", got, err)
	}
	if _, err := pg.GetCapabilityDefinition(ctx, "nope"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing definition: %v", err)
	}

	edit := &common.CapabilityDefinition{ID: d.ID, Name: "Restart payment service", CapabilitySpec: spec}
	if err := pg.UpdateCapabilityDefinition(ctx, edit, 1, ""); err != nil {
		t.Fatal(err)
	}
	if edit.Version != 2 || edit.CreatedBy != admin.ID || edit.UpdatedBy != "" {
		t.Fatalf("updated = %+v", edit)
	}
	if err := pg.UpdateCapabilityDefinition(ctx, edit, 1, admin.ID); !errors.Is(err, ErrCapabilityStale) {
		t.Fatalf("stale edit: %v", err)
	}
	if err := pg.UpdateCapabilityDefinition(ctx, &common.CapabilityDefinition{ID: "nope"}, 1, ""); !errors.Is(err, ErrNotFound) {
		t.Fatalf("edit of missing definition: %v", err)
	}
	other := &common.CapabilityDefinition{Name: "Read logs", CapabilitySpec: spec}
	if err := pg.CreateCapabilityDefinition(ctx, other, admin.ID); err != nil {
		t.Fatal(err)
	}
	clash := &common.CapabilityDefinition{ID: other.ID, Name: "RESTART payment service", CapabilitySpec: spec}
	if err := pg.UpdateCapabilityDefinition(ctx, clash, 1, ""); !errors.Is(err, ErrCapabilityNameTaken) {
		t.Fatalf("rename onto a live name: %v", err)
	}

	versions, err := pg.ListCapabilityVersions(ctx, d.ID)
	if err != nil || len(versions) != 2 || versions[0].Version != 2 || versions[1].Name != "Restart payments" ||
		versions[1].Description != "after a push" || versions[1].CreatedBy != admin.ID {
		t.Fatalf("versions = %+v, %v", versions, err)
	}
	if _, err := pg.ListCapabilityVersions(ctx, "nope"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("versions of missing definition: %v", err)
	}
	if v, err := pg.GetCapabilityVersion(ctx, d.ID, 1); err != nil || v.Name != "Restart payments" {
		t.Fatalf("v1 = %+v, %v", v, err)
	}
	if _, err := pg.GetCapabilityVersion(ctx, d.ID, 3); !errors.Is(err, ErrNotFound) {
		t.Fatalf("v3: %v", err)
	}

	if ok, err := pg.ArchiveCapabilityDefinition(ctx, d.ID, admin.ID); !ok || err != nil {
		t.Fatalf("archive = %v, %v", ok, err)
	}
	if ok, err := pg.ArchiveCapabilityDefinition(ctx, d.ID, admin.ID); ok || err != nil {
		t.Fatalf("second archive = %v, %v", ok, err)
	}
	if _, err := pg.ArchiveCapabilityDefinition(ctx, "nope", ""); !errors.Is(err, ErrNotFound) {
		t.Fatalf("archive of missing definition: %v", err)
	}
	if err := pg.UpdateCapabilityDefinition(ctx, edit, 2, ""); !errors.Is(err, ErrCapabilityArchived) {
		t.Fatalf("edit of archived definition: %v", err)
	}
	live, err := pg.ListCapabilityDefinitions(ctx, false)
	if err != nil || len(live) != 1 || live[0].ID != other.ID {
		t.Fatalf("live = %+v, %v", live, err)
	}
	all, err := pg.ListCapabilityDefinitions(ctx, true)
	if err != nil || len(all) != 2 || all[1].ArchivedAt == nil {
		t.Fatalf("all = %+v, %v", all, err)
	}
	// A version row already holding the next number makes the edit fail
	// as a whole: the definition keeps its current version.
	if _, err := pg.db.ExecContext(ctx, `INSERT INTO capability_versions (definition_id, version, name, spec, created_at)
		VALUES ($1, 2, 'squatter', '{"targets":[]}', now())`, other.ID); err != nil {
		t.Fatal(err)
	}
	if err := pg.UpdateCapabilityDefinition(ctx, &common.CapabilityDefinition{ID: other.ID, Name: "Read logs v2", CapabilitySpec: spec}, 1, ""); err == nil {
		t.Fatal("edit over an existing version number succeeded")
	}
	if cur, _ := pg.GetCapabilityDefinition(ctx, other.ID); cur.Version != 1 || cur.Name != "Read logs" {
		t.Fatalf("failed edit was partly applied: %+v", cur)
	}

	// The archived name can be reused.
	reuse := &common.CapabilityDefinition{Name: "Restart payment service", CapabilitySpec: spec}
	if err := pg.CreateCapabilityDefinition(ctx, reuse, ""); err != nil {
		t.Fatalf("reuse archived name: %v", err)
	}
}

// Rows that no longer decode are reported, not returned half-filled.
func TestCorruptPolicyAndCapabilityRows(t *testing.T) {
	pg := openTestPostgres(t)
	ctx := context.Background()
	if _, err := pg.db.ExecContext(ctx, `INSERT INTO ticket_policy (id, policy, updated_at) VALUES (1, '[]', now())`); err != nil {
		t.Fatal(err)
	}
	if _, err := pg.GetTicketPolicy(ctx); err == nil {
		t.Fatal("corrupt ticket policy decoded")
	}
	if _, err := pg.db.ExecContext(ctx, `
		INSERT INTO capability_definitions (id, name, spec, version, created_at, updated_at) VALUES ('bad', 'Bad', '[]', 1, now(), now());
		INSERT INTO capability_versions (definition_id, version, name, spec, created_at) VALUES ('bad', 1, 'Bad', '[]', now())`); err != nil {
		t.Fatal(err)
	}
	if _, err := pg.GetCapabilityDefinition(ctx, "bad"); err == nil || errors.Is(err, ErrNotFound) {
		t.Fatalf("corrupt definition: %v", err)
	}
	if _, err := pg.ListCapabilityDefinitions(ctx, true); err == nil {
		t.Fatal("corrupt definition listed")
	}
	if err := pg.UpdateCapabilityDefinition(ctx, &common.CapabilityDefinition{ID: "bad", Name: "Bad"}, 1, ""); err == nil || errors.Is(err, ErrNotFound) {
		t.Fatalf("edit of corrupt definition: %v", err)
	}
	if _, err := pg.GetCapabilityVersion(ctx, "bad", 1); err == nil || errors.Is(err, ErrNotFound) {
		t.Fatalf("corrupt version: %v", err)
	}
}
