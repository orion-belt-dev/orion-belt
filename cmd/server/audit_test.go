package main

import (
	"context"
	"testing"

	"github.com/orion-belt-dev/orion-belt/pkg/common"
	"github.com/orion-belt-dev/orion-belt/pkg/database"
)

type auditStore struct {
	database.Store
	logs     []*common.AuditLog
	unlinked []string
}

func (s *auditStore) GetUserByUsername(_ context.Context, name string) (*common.User, error) {
	if name != "alice" {
		return nil, database.ErrNotFound
	}
	return &common.User{ID: "u1", Username: name}, nil
}

func (s *auditStore) UnbindIdPIdentities(_ context.Context, userID string) (int64, error) {
	s.unlinked = append(s.unlinked, userID)
	return 1, nil
}

func TestUnlinkSSO(t *testing.T) {
	store := &auditStore{}
	ctx := context.Background()
	// A typo must not fall through to "everyone".
	if _, err := unlinkSSO(ctx, store, "alcie"); err == nil || len(store.unlinked) != 0 {
		t.Fatalf("unknown user: err=%v, unlinked=%q", err, store.unlinked)
	}
	for _, name := range []string{"alice", ""} {
		if n, err := unlinkSSO(ctx, store, name); err != nil || n != 1 {
			t.Errorf("unlinkSSO(%q) = %d, %v", name, n, err)
		}
	}
	if len(store.unlinked) != 2 || store.unlinked[0] != "u1" || store.unlinked[1] != "" {
		t.Errorf("unlinked = %q", store.unlinked)
	}
	if len(store.logs) != 2 || store.logs[0].Action != "user.sso.unlink" || store.logs[0].Resource != "user:u1" {
		t.Errorf("audit = %+v", store.logs)
	}
}

func (s *auditStore) CreateAuditLog(_ context.Context, l *common.AuditLog) error {
	s.logs = append(s.logs, l)
	return nil
}

// A server-CLI change is attributed to the CLI and the host account, never
// left unrecorded.
func TestAuditLocalMarksServerCLIChanges(t *testing.T) {
	store := &auditStore{}
	auditLocal(context.Background(), store, "", "user.create", "user:u1", map[string]interface{}{"username": "breakglass"})
	if len(store.logs) != 1 {
		t.Fatalf("logs = %+v", store.logs)
	}
	l := store.logs[0]
	if l.Action != "user.create" || l.Resource != "user:u1" || l.UserID != "" {
		t.Errorf("entry = %+v", l)
	}
	if l.Metadata["via"] != "server-cli" || l.Metadata["username"] != "breakglass" || l.Metadata["host"] == nil {
		t.Errorf("metadata = %+v", l.Metadata)
	}
}
