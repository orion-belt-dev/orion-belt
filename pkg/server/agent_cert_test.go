package server

import (
	"context"
	"errors"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/orion-belt-dev/orion-belt/pkg/common"
	"github.com/orion-belt-dev/orion-belt/pkg/database"
)

// A certificate belongs to the machine it was issued to, not to its name.
func TestGateway_DeletedMachinesCertificateIsUseless(t *testing.T) {
	h := startHarness(t, caConfig)
	ctx := context.Background()
	issue := func(id string) ssh.Signer {
		t.Helper()
		cert, err := h.srv.ca.IssueHostCert(ctx, id, []string{h.machine.Name}, h.agentKey.PublicKey(), time.Hour)
		if err != nil {
			t.Fatal(err)
		}
		s, _ := ssh.NewCertSigner(cert, h.agentKey)
		return s
	}
	old := issue(h.machine.ID)
	foreign := issue("some-other-machine") // valid and never revoked
	if err := h.srv.store.DeleteMachine(ctx, h.machine.ID); err != nil {
		t.Fatal(err)
	}
	replacement := common.NewMachine(h.machine.Name, "10.0.0.2", 22, nil)
	if err := h.srv.store.CreateMachine(ctx, replacement); err != nil {
		t.Fatal(err)
	}
	for name, signer := range map[string]ssh.Signer{"deleted machine": old, "other machine": foreign} {
		if _, err := h.dial(t, h.machine.Name, signer); err == nil {
			t.Errorf("certificate of the %s opened the replacement", name)
		}
	}
	if _, err := h.dial(t, h.machine.Name, issue(replacement.ID)); err != nil {
		t.Errorf("the replacement's own certificate: %v", err)
	}
}

// lookupFailStore cannot look up machines by name or certificates by serial.
type lookupFailStore struct {
	database.Store
	byName bool
}

func (s lookupFailStore) GetMachineByName(ctx context.Context, name string) (*common.Machine, error) {
	if s.byName {
		return nil, errors.New("database down")
	}
	return s.Store.GetMachineByName(ctx, name)
}

func (s lookupFailStore) GetSSHCertificateBySerial(context.Context, string) (*common.SSHCertificate, error) {
	return nil, errors.New("database down")
}

// When the state or the certificate record cannot be read, the agent is
// refused; it tries again on its own.
func TestGateway_AgentAuthFailsClosed(t *testing.T) {
	for name, byName := range map[string]bool{"machine": true, "certificate": false} {
		t.Run(name, func(t *testing.T) {
			h := startHarnessWith(t, caConfig, func(s *Server) { s.store = lookupFailStore{s.store, byName} })
			signer := h.agentKey
			if !byName {
				cert, err := h.srv.ca.IssueHostCert(context.Background(), h.machine.ID, []string{h.machine.Name}, h.agentKey.PublicKey(), time.Hour)
				if err != nil {
					t.Fatal(err)
				}
				signer, _ = ssh.NewCertSigner(cert, h.agentKey)
			}
			if _, err := h.dial(t, h.machine.Name, signer); err == nil {
				t.Error("agent signed in")
			}
		})
	}
}
