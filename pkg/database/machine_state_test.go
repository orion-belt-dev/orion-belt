package database

import (
	"errors"
	"testing"
	"time"

	"github.com/orion-belt-dev/orion-belt/pkg/common"
)

// The agent's connection and the admin's edits are written separately, so
// neither undoes the other.
func TestMachineStateAndConnectionAreIndependent(t *testing.T) {
	f := newFixture(t)
	now := time.Now()
	set := func(connected bool, want string) *common.Machine {
		t.Helper()
		if state, err := f.pg.SetMachineConnection(f.ctx, f.machine.ID, connected, &now); err != nil || state != want {
			t.Fatalf("SetMachineConnection = %q, %v, want %q", state, err, want)
		}
		m, err := f.pg.GetMachine(f.ctx, f.machine.ID)
		if err != nil {
			t.Fatal(err)
		}
		return m
	}
	stale := set(true, "active")
	if !stale.IsActive || stale.LastSeenAt == nil {
		t.Fatalf("connected machine = %+v", stale)
	}

	edit := *stale
	edit.AdminState, edit.Hostname = common.MachineStateRevoked, "10.9.9.9"
	if err := f.pg.UpdateMachine(f.ctx, &edit); err != nil {
		t.Fatal(err)
	}
	if m := set(true, "revoked"); m.IsActive || m.AdminState != "revoked" || m.Hostname != "10.9.9.9" {
		t.Errorf("reconnect changed an admin's edit: %+v", m)
	}
	// An edit that leaves the state alone does not carry a stale one along.
	stale.AdminState = ""
	if err := f.pg.UpdateMachine(f.ctx, stale); err != nil {
		t.Fatal(err)
	}
	if m, _ := f.pg.GetMachine(f.ctx, f.machine.ID); m.AdminState != "revoked" || m.IsActive {
		t.Errorf("edit without a state = %+v", m)
	}
	if _, err := f.pg.SetMachineConnection(f.ctx, "ghost", true, nil); !errors.Is(err, ErrNotFound) {
		t.Errorf("SetMachineConnection(ghost) = %v", err)
	}
}

// Upgrading reads the state the console kept in the status tag, once.
func TestMigrateSeedsMachineStateFromTags(t *testing.T) {
	f := newFixture(t)
	want := map[string]string{"paused": "paused", "revoked": "revoked", "archived": "archived", "retired": "active", "": "active"}
	ids := map[string]string{}
	for tag := range want {
		m := common.NewMachine("seed-"+tag, "h", 22, map[string]string{"status": tag})
		m.IsActive = true
		if err := f.pg.CreateMachine(f.ctx, m); err != nil {
			t.Fatal(err)
		}
		ids[tag] = m.ID
	}
	if _, err := f.pg.db.Exec(`UPDATE machines SET tags = 'null' WHERE id = $1`, f.machine.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.pg.db.Exec(`ALTER TABLE machines DROP COLUMN admin_state`); err != nil {
		t.Fatal(err)
	}
	if err := f.pg.Migrate(f.ctx); err != nil {
		t.Fatal(err)
	}
	for tag, state := range want {
		if m, err := f.pg.GetMachine(f.ctx, ids[tag]); err != nil || m.AdminState != state || m.IsActive != (state == "active") {
			t.Errorf("status tag %q became %+v, %v; want %s", tag, m, err, state)
		}
	}

	// A later start does not read the tag again.
	m, _ := f.pg.GetMachine(f.ctx, ids["revoked"])
	m.AdminState = common.MachineStateActive
	if err := f.pg.UpdateMachine(f.ctx, m); err != nil {
		t.Fatal(err)
	}
	if err := f.pg.Migrate(f.ctx); err != nil {
		t.Fatal(err)
	}
	if m, _ = f.pg.GetMachine(f.ctx, m.ID); m.AdminState != "active" {
		t.Errorf("a second migration reset the state to %s", m.AdminState)
	}
}
