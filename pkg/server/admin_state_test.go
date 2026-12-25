package server

import (
	"context"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/orion-belt-dev/orion-belt/pkg/ca"
	"github.com/orion-belt-dev/orion-belt/pkg/common"
	"github.com/orion-belt-dev/orion-belt/pkg/database"
)

func (h *harness) setState(t *testing.T, state string) {
	t.Helper()
	m, err := h.srv.store.GetMachine(context.Background(), h.machine.ID)
	if err != nil {
		t.Fatal(err)
	}
	m.AdminState = state
	if err := h.srv.store.UpdateMachine(context.Background(), m); err != nil {
		t.Fatal(err)
	}
}

// A paused machine keeps its agent and refuses sessions, and an agent that
// reconnects does not undo that. Resuming needs no reconnect.
func TestGateway_PausedMachine(t *testing.T) {
	h := startHarness(t, nil)
	h.grant(t, "root")
	h.grantType(t, common.AccessTypeRDP, nil)
	h.connectAgent(t)
	h.setState(t, common.MachineStatePaused)
	first := h.connectAgent(t)

	if r := h.runClient(t, "alice+web-01", "uptime", ""); r.status != 1 || !strings.Contains(r.out, "paused by an administrator") {
		t.Errorf("session on a paused machine = %+v", r)
	}
	if _, err := h.tunnelEcho(t, "web-01:3389", "x"); err == nil || !strings.Contains(err.Error(), "paused by an administrator") {
		t.Errorf("tunnel to a paused machine = %v", err)
	}
	if h.machineActive(t) {
		t.Error("a paused machine is reported active")
	}

	h.setState(t, common.MachineStateActive)
	if r := h.runClient(t, "alice+web-01", "uptime", ""); r.status != 5 {
		t.Errorf("session after resuming = %+v", r)
	}

	// An ordinary disconnect must never lock the agent out.
	first.conn.Close()
	eventually(t, "the disconnect", func() bool { return len(h.srv.ListConnectedAgents()) == 0 })
	h.connectAgent(t)
	eventually(t, "the machine to be active again", func() bool { return h.machineActive(t) })
	if r := h.runClient(t, "alice+web-01", "uptime", ""); r.status != 5 {
		t.Errorf("session after a reconnect = %+v", r)
	}
}

func TestGateway_RevokedAgentStaysOut(t *testing.T) {
	h := startHarness(t, caConfig)
	cert, err := h.srv.ca.IssueHostCert(context.Background(), h.machine.ID, []string{h.machine.Name}, h.agentKey.PublicKey(), time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	certSigner, _ := ssh.NewCertSigner(cert, h.agentKey)

	for _, state := range []string{common.MachineStateRevoked, common.MachineStateArchived} {
		h.setState(t, state)
		for name, signer := range map[string]ssh.Signer{"key": h.agentKey, "certificate": certSigner} {
			if _, err := h.dial(t, h.machine.Name, signer); err == nil {
				t.Errorf("%s agent signed in with its %s", state, name)
			}
		}
	}

	h.setState(t, common.MachineStateActive)
	c, err := h.dial(t, h.machine.Name, certSigner)
	if err != nil {
		t.Fatalf("restored agent: %v", err)
	}
	waitAgent(t, h)
	// Revoked while connected: no fresh certificate.
	h.setState(t, common.MachineStateRevoked)
	if ok, _, _ := c.SendRequest(ca.AgentCertRenewRequest, true, ssh.MarshalAuthorizedKey(h.agentKey.PublicKey())); ok {
		t.Error("a revoked machine renewed its certificate")
	}
}

// raceStore reports an admin state, or an error, that the gateway only sees
// once the agent is past authentication.
type raceStore struct {
	database.Store
	state string
	err   error
}

func (s *raceStore) SetMachineConnection(ctx context.Context, id string, connected bool, seen *time.Time) (string, error) {
	if !connected {
		return s.Store.SetMachineConnection(ctx, id, connected, seen)
	}
	return s.state, s.err
}

func TestGateway_RevokeOrDeleteDuringSignInDisconnects(t *testing.T) {
	for name, race := range map[string]*raceStore{
		"revoked": {state: common.MachineStateRevoked},
		"deleted": {err: database.ErrNotFound},
	} {
		t.Run(name, func(t *testing.T) {
			h := startHarnessWith(t, nil, func(s *Server) { race.Store = s.store; s.store = race })
			c, err := h.dial(t, h.machine.Name, h.agentKey)
			if err != nil {
				return // closed before the client finished its handshake
			}
			closed := make(chan struct{})
			go func() { _ = c.Wait(); close(closed) }()
			select {
			case <-closed:
			case <-time.After(5 * time.Second):
				t.Error("the agent stayed connected")
			}
		})
	}
}

// Edits made while an agent is connected survive its disconnect.
func TestGateway_DisconnectKeepsAdminEdits(t *testing.T) {
	h := startHarness(t, nil)
	a := h.connectAgent(t)
	eventually(t, "the machine to be active", func() bool { return h.machineActive(t) })
	ctx := context.Background()
	m, _ := h.srv.store.GetMachine(ctx, h.machine.ID)
	m.Hostname, m.Tags = "10.9.9.9", map[string]string{"env": "prod"}
	if err := h.srv.store.UpdateMachine(ctx, m); err != nil {
		t.Fatal(err)
	}
	a.conn.Close()
	eventually(t, "the machine to be inactive", func() bool { return !h.machineActive(t) })
	if m, _ = h.srv.store.GetMachine(ctx, h.machine.ID); m.Hostname != "10.9.9.9" || m.Tags["env"] != "prod" {
		t.Errorf("after disconnect: %+v", m)
	}
}
