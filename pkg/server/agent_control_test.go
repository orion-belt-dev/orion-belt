package server

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"

	"github.com/orion-belt-dev/orion-belt/pkg/agent"
	"github.com/orion-belt-dev/orion-belt/pkg/common"
)

// connectRealAgent runs the actual agent against the gateway as web-01.
func (h *harness) connectRealAgent(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	path, signer := writePrivateKey(t, dir, "agent")
	ctx := context.Background()
	u, err := h.srv.store.GetUser(ctx, h.machine.AgentID)
	if err != nil {
		t.Fatal(err)
	}
	u.PublicKey = string(ssh.MarshalAuthorizedKey(signer.PublicKey()))
	if err := h.srv.store.UpdateUser(ctx, u); err != nil {
		t.Fatal(err)
	}
	cfg := &common.Config{}
	cfg.Server.Host, cfg.Server.Port = "127.0.0.1", h.cfg.Server.Port
	cfg.Auth.KeyFile = path
	cfg.Auth.KnownHosts = filepath.Join(dir, "known_hosts")
	cfg.Agent.Name = h.machine.Name
	a, err := agent.New(cfg, common.NewLoggerTo(common.ERROR, &syncBuffer{}))
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = a.Start() }()
	t.Cleanup(func() { _ = a.Stop(ctx) })
	waitAgent(t, h)
}

// Users cannot manage the agent through a session, however the command and
// the target are spelled; admins still can, through the gateway.
func TestGateway_UsersCannotSendAgentCommands(t *testing.T) {
	h := startHarness(t, nil)
	h.connectRealAgent(t)
	h.grant(t, "root")

	attempts := [][2]string{
		{"alice+root%web-01", "orion:drain 60"},
		{"alice+root%web-01", "  orion:status"},
		{"alice", "root@web-01 orion:info"},
		{"alice", "web-01 orion:reload"},
		{"alice", "@web-01 orion:drain 60"},
	}
	for _, a := range attempts {
		if r := h.runClient(t, a[0], a[1], ""); r.status != 1 || strings.Contains(r.out, `"ok"`) || strings.Contains(r.out, "draining") {
			t.Errorf("%q as %q: status=%d out=%q", a[1], a[0], r.status, r.out)
		}
	}
	if n := len(h.commandDenials(t)); n != len(attempts) {
		t.Errorf("%d denials audited, want %d", n, len(attempts))
	}
	out, err := h.srv.SendAgentCommand(h.machine.ID, "orion:status")
	if err != nil || strings.Contains(string(out), `"draining":true`) {
		t.Errorf("admin status = %s, %v", out, err)
	}
	if _, err := h.srv.SendAgentCommand(h.machine.ID, "orion:drain 0"); err != nil {
		t.Errorf("admin drain = %v", err)
	}
	if _, err := h.srv.SendAgentCommand(h.machine.ID, "orion:undrain"); err != nil {
		t.Errorf("admin undrain = %v", err)
	}
}

func TestParseExecTargetAlwaysNamesAUser(t *testing.T) {
	for _, line := range []string{"@web-01 id", "web-01 id"} {
		if user, machine, cmd := parseExecTarget(line); user != "root" || machine != "web-01" || cmd != "id" {
			t.Errorf("parseExecTarget(%q) = %q, %q, %q", line, user, machine, cmd)
		}
	}
}
