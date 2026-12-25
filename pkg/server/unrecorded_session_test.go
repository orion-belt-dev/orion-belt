package server

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/orion-belt-dev/orion-belt/pkg/common"
	"github.com/orion-belt-dev/orion-belt/pkg/database"
)

// noSessionStore cannot write session records.
type noSessionStore struct{ database.Store }

func (noSessionStore) CreateSession(context.Context, *common.Session) error {
	return errors.New("disk full")
}

// No record or no recording means no session, and nothing runs on the host.
func TestGateway_RefusesSessionsItCannotRecord(t *testing.T) {
	refused := func(t *testing.T, h *harness) {
		t.Helper()
		h.grant(t, "root")
		h.connectAgent(t)
		if r := h.runClient(t, "alice+web-01", "uptime", ""); r.status != 1 || !strings.Contains(r.out, "could not be recorded") || strings.Contains(r.out, "ran") {
			t.Errorf("unrecordable session = %+v", r)
		}
	}
	t.Run("no session record", func(t *testing.T) {
		refused(t, startHarnessWith(t, nil, func(s *Server) { s.store = noSessionStore{s.store} }))
	})
	t.Run("no recording", func(t *testing.T) {
		h := startHarness(t, nil)
		if err := os.RemoveAll(h.srv.recorder.GetRecordingStoragePath()); err != nil {
			t.Fatal(err)
		}
		refused(t, h)
		if live, err := h.srv.store.ListActiveSessions(context.Background()); err != nil || len(live) != 0 {
			t.Errorf("refused session left open: %v, %v", live, err)
		}
	})
}

func TestGateway_LostRecordingIsAudited(t *testing.T) {
	h := startHarness(t, nil)
	h.grant(t, "root")
	h.connectAgent(t)
	dir := h.srv.recorder.GetRecordingStoragePath()
	done := make(chan struct{})
	go func() { defer close(done); h.runClient(t, "alice+web-01", "hang", "") }()
	eventually(t, "the session", func() bool {
		live, _ := h.srv.store.ListActiveSessions(context.Background())
		return len(live) == 1
	})
	time.Sleep(200 * time.Millisecond) // the storage check runs right after the record
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	_ = h.srv.DisconnectAgent(h.machine.ID)
	<-done
	eventually(t, "the audit entry", func() bool { return len(h.auditActions(t, common.ActionRecordingFailed)) == 1 })
}
