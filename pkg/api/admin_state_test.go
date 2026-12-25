package api

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/orion-belt-dev/orion-belt/pkg/common"
)

func TestMachines_AdminState(t *testing.T) {
	e := newEnv(t, nil)
	path := "/api/v1/admin/machines/" + e.machine.ID
	put := func(code int, body map[string]any) map[string]any {
		t.Helper()
		r := e.do("PUT", path, e.adminKey, body)
		e.expect(r, code)
		return r.obj(t)
	}
	check := func(what string, m map[string]any, state string, active bool) {
		t.Helper()
		if m["admin_state"] != state || m["is_active"] != active {
			t.Errorf("%s: state=%v active=%v, want %s %v", what, m["admin_state"], m["is_active"], state, active)
		}
	}
	e.agents.connected = []string{e.machine.ID}

	check("activate", put(200, map[string]any{"admin_state": "active"}), "active", true)
	check("pause", put(200, map[string]any{"admin_state": "paused"}), "paused", false)
	if len(e.agents.disconnected) != 0 {
		t.Error("pausing disconnected the agent")
	}
	check("resume, older form", put(200, map[string]any{"is_active": true}), "active", true)
	check("pause, older form", put(200, map[string]any{"is_active": false}), "paused", false)
	check("unrelated edit", put(200, map[string]any{"hostname": "h2"}), "paused", false)

	check("revoke", put(200, map[string]any{"admin_state": "revoked", "tags": map[string]string{"status": "paused", "env": "prod"}}), "revoked", false)
	if len(e.agents.disconnected) != 1 {
		t.Errorf("revoking disconnected %v", e.agents.disconnected)
	}
	if m, _ := e.store.GetMachine(context.Background(), e.machine.ID); m.Tags["status"] != "" || m.Tags["env"] != "prod" {
		t.Errorf("tags after revoke = %v", m.Tags)
	}
	put(409, map[string]any{"is_active": true})
	check("older form cannot soften a revoke", put(200, map[string]any{"is_active": false}), "revoked", false)
	put(400, map[string]any{"admin_state": "gone"})

	e.agents.connected = nil
	check("restore while offline", put(200, map[string]any{"admin_state": "active"}), "active", false)
	if l := e.lastAudit("machine.update"); l.Metadata["admin_state"] != "active" || l.Metadata["previous_admin_state"] != "revoked" {
		t.Errorf("audit = %v", l.Metadata)
	}

	r := e.do("DELETE", path+"?archive=true", e.adminKey, nil)
	e.expect(r, 200)
	check("archive", r.obj(t)["machine"].(map[string]any), "archived", false)
	if len(e.agents.disconnected) != 2 {
		t.Error("archiving left the agent connected")
	}
}

func TestPausedMachine_RefusesTerminalAndFiles(t *testing.T) {
	e := newEnv(t, nil)
	e.withAgentBridge(func(string, []byte) (string, uint32) { return "", 0 })
	e.grant(e.alice, "root")
	e.bridge.machines[e.machine.Name].AdminState = common.MachineStatePaused

	_, resp, err := e.dialWS("/api/v1/terminal/ws?machine="+e.machine.Name+"&user=root", e.aliceKey)
	if err == nil || resp == nil || resp.StatusCode != http.StatusForbidden {
		t.Errorf("terminal on a paused machine = %v, %v", resp, err)
	}
	r := e.do("GET", "/api/v1/files/list?machine="+e.machine.Name+"&user=root&path=/", e.aliceKey, nil)
	if r.code < 400 {
		t.Errorf("file list on a paused machine = %d %s", r.code, r.body)
	}
}

func TestRequestedMachineState(t *testing.T) {
	yes := true
	if _, err := requestedMachineState("archived", nil, &yes); err == nil || !strings.Contains(err.Error(), "archived") {
		t.Errorf("is_active on an archived machine = %v", err)
	}
	if s, err := requestedMachineState("active", nil, nil); s != "" || err != nil {
		t.Errorf("no state asked for = %q, %v", s, err)
	}
}
