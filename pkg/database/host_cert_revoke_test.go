package database

import (
	"testing"
	"time"

	"github.com/orion-belt-dev/orion-belt/pkg/common"
)

func TestDeleteMachineRevokesItsHostCertificates(t *testing.T) {
	f := newFixture(t)
	add := func(serial, certType, subject string) {
		t.Helper()
		if err := f.pg.CreateSSHCertificate(f.ctx, &common.SSHCertificate{
			ID: serial, Serial: serial, CertType: certType, SubjectID: subject, KeyID: "k",
			Principals: []string{"web-01"}, IssuedAt: time.Now(), ExpiresAt: time.Now().Add(time.Hour),
		}); err != nil {
			t.Fatal(err)
		}
	}
	add("1", common.CATypeHost, f.machine.ID)
	add("2", common.CATypeHost, "other-machine")
	if err := f.pg.DeleteMachine(f.ctx, f.machine.ID); err != nil {
		t.Fatal(err)
	}
	revoked, err := f.pg.ListRevokedCertSerials(f.ctx)
	if err != nil || len(revoked) != 1 {
		t.Errorf("revoked = %v, %v; want only the deleted machine's", revoked, err)
	}
}
