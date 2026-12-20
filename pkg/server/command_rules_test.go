package server

import (
	"context"
	"strings"
	"testing"

	"github.com/orion-belt-dev/orion-belt/pkg/common"
)

func (h *harness) commandRule(t *testing.T, r *common.CommandRule) {
	t.Helper()
	if err := h.srv.store.CreateCommandRule(context.Background(), r); err != nil {
		t.Fatal(err)
	}
}

func (h *harness) commandDenials(t *testing.T) []*common.AuditLog {
	t.Helper()
	logs, err := h.srv.store.ListAuditLogs(context.Background(), 20, 0, map[string]interface{}{"action": common.ActionCommandDenied})
	if err != nil {
		t.Fatal(err)
	}
	return logs
}

// An allow list lets exactly its commands through, refuses everything else
// before the agent sees it, and refuses interactive shells.
func TestGateway_CommandAllowList(t *testing.T) {
	h := startHarness(t, nil)
	agent := h.connectAgent(t)
	h.grant(t, "root")
	h.commandRule(t, &common.CommandRule{Name: "web", MachineID: h.machine.ID, Allow: []string{"systemctl status *", "uptime"}})

	if res := h.runClient(t, "alice+web-01", "systemctl status nginx", ""); res.status != 5 {
		t.Fatalf("allowed command = %+v", res)
	}
	for _, cmd := range []string{"id", "uptime; id", "uptime && id", "uptime $(id)"} {
		res := h.runClient(t, "alice+web-01", cmd, "")
		if res.status != 1 || !strings.Contains(res.out, "Command refused on web-01") {
			t.Errorf("%q = %+v", cmd, res)
		}
	}
	// The exec form with the target in the command is checked the same way.
	if res := h.runClient(t, "alice", "root@web-01 id", ""); res.status != 1 || !strings.Contains(res.out, "allow list") {
		t.Errorf("exec form = %+v", res)
	}
	if res := h.runClient(t, "alice+web-01", "", "ls\n"); res.status != 1 || !strings.Contains(res.out, "interactive shells are not allowed") {
		t.Errorf("interactive shell = %+v", res)
	}

	agent.mu.Lock()
	execs := append([]string(nil), agent.execs...)
	agent.mu.Unlock()
	if len(execs) != 1 || execs[0] != "systemctl status nginx" {
		t.Errorf("agent ran %v; only the allowed command may reach it", execs)
	}
	denials := h.commandDenials(t)
	if len(denials) != 6 {
		t.Fatalf("denials audited = %d, want 6", len(denials))
	}
	var sawShell bool
	for _, d := range denials {
		if d.UserID != h.alice.ID || d.Resource != "machine:"+h.machine.ID || d.Metadata["source"] != "ssh" {
			t.Errorf("denial entry = %+v", d)
		}
		if d.Metadata["interactive"] == true {
			sawShell = true
		}
	}
	if !sawShell {
		t.Error("the refused shell was not audited as interactive")
	}
	// A refused command opens no session.
	if sessions, _ := h.srv.store.ListUserSessions(context.Background(), h.alice.ID, 10, 0); len(sessions) != 1 {
		t.Errorf("sessions = %d, want 1", len(sessions))
	}
}

// Deny rules refuse matching commands and leave shells and other commands
// alone.
func TestGateway_CommandDenyList(t *testing.T) {
	h := startHarness(t, nil)
	ctx := context.Background()
	h.machine.Tags = map[string]string{"env": "prod"}
	if err := h.srv.store.UpdateMachine(ctx, h.machine); err != nil {
		t.Fatal(err)
	}
	h.connectAgent(t)
	h.grant(t, "root")
	h.commandRule(t, &common.CommandRule{Name: "prod", MachineTags: map[string]string{"env": "prod"}, Deny: []string{"rm *"}})

	if res := h.runClient(t, "alice+web-01", "ls -la; rm -rf /srv", ""); res.status != 1 || !strings.Contains(res.out, `deny pattern "rm *"`) {
		t.Errorf("denied command = %+v", res)
	}
	if res := h.runClient(t, "alice+web-01", "uptime", ""); res.status != 5 {
		t.Errorf("other command = %+v", res)
	}
	if res := h.runClient(t, "alice+web-01", "", "ls\n"); res.status != 7 {
		t.Errorf("shell under a deny list = %+v", res)
	}
	if d := h.commandDenials(t); len(d) != 1 || d[0].Metadata["command"] != "ls -la; rm -rf /srv" {
		t.Errorf("denials = %+v", d)
	}
}
