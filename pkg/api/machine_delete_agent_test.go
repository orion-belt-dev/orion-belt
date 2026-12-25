package api

import (
	"context"
	"testing"

	"github.com/orion-belt-dev/orion-belt/pkg/common"
)

// Deleting a machine must not delete a human account its agent_id was pointed
// at: agent_id is settable, so without a guard an operator could point it at
// an admin and delete that admin through machine delete, past the admin-only
// guard on deleteUser.
func TestMachines_DeleteDoesNotRemoveHumanAgentID(t *testing.T) {
	e := newEnv(t, nil)
	ctx := context.Background()

	// An operator reaches the machine routes and can read the directory, so
	// the admin's ID is known to them.
	if r := e.do("PUT", "/api/v1/admin/machines/"+e.machine.ID, e.operatorKey, map[string]any{"agent_id": e.admin.ID}); r.code != 200 {
		t.Fatalf("set agent_id: %d %s", r.code, r.body)
	}
	if r := e.do("DELETE", "/api/v1/admin/machines/"+e.machine.ID, e.operatorKey, nil); r.code != 200 {
		t.Fatalf("delete machine: %d %s", r.code, r.body)
	}
	if _, err := e.store.GetUser(ctx, e.admin.ID); err != nil {
		t.Fatalf("admin account deleted through machine delete: %v", err)
	}

	// A plain user pointed at by agent_id is spared too (its email is not in
	// the reserved agent domain).
	m := common.NewMachine("app-9", "10.0.0.9", 22, nil)
	m.AgentID = e.alice.ID
	if err := e.store.CreateMachine(ctx, m); err != nil {
		t.Fatal(err)
	}
	if r := e.do("DELETE", "/api/v1/admin/machines/"+m.ID, e.adminKey, nil); r.code != 200 {
		t.Fatalf("delete machine: %d %s", r.code, r.body)
	}
	if _, err := e.store.GetUser(ctx, e.alice.ID); err != nil {
		t.Fatalf("plain user deleted through machine delete: %v", err)
	}
}

// A genuine synthetic agent account is still removed with its machine.
func TestMachines_DeleteRemovesSyntheticAgent(t *testing.T) {
	e := newEnv(t, nil)
	ctx := context.Background()

	agent := common.NewUser("edge-1", common.AgentUserEmail("edge-1"), testPubKey, false)
	if err := e.store.CreateUser(ctx, agent); err != nil {
		t.Fatal(err)
	}
	m := common.NewMachine("edge-1", "10.0.0.8", 22, nil)
	m.AgentID = agent.ID
	if err := e.store.CreateMachine(ctx, m); err != nil {
		t.Fatal(err)
	}
	if r := e.do("DELETE", "/api/v1/admin/machines/"+m.ID, e.adminKey, nil); r.code != 200 {
		t.Fatalf("delete machine: %d %s", r.code, r.body)
	}
	if _, err := e.store.GetUser(ctx, agent.ID); err == nil {
		t.Fatal("synthetic agent account should have been removed with its machine")
	}
}
