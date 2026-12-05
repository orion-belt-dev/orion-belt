package server

import (
	"context"
	"testing"

	"github.com/orion-belt-dev/orion-belt/pkg/common"
)

// The recorder links a ticket a plugin opened to its request once, audits
// the link, and refuses references a requester could not have given.
func TestTicketRecorder(t *testing.T) {
	cfg := baseConfig(t)
	resetDB(t)
	srv, err := New(cfg, common.NewLoggerTo(common.ERROR, &syncBuffer{}))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer srv.Stop(context.Background())
	ctx := context.Background()

	user := common.NewUser("alice", "alice@example.com", "", false)
	machine := common.NewMachine("web-01", "10.0.0.1", 22, nil)
	if err := srv.store.CreateUser(ctx, user); err != nil {
		t.Fatal(err)
	}
	if err := srv.store.CreateMachine(ctx, machine); err != nil {
		t.Fatal(err)
	}
	req := common.NewAccessRequest(user.ID, machine.ID, []string{"root"}, "deploy", 600)
	if err := srv.store.CreateAccessRequest(ctx, req); err != nil {
		t.Fatal(err)
	}

	record := ticketRecorder(srv.store, srv.logger)
	for _, bad := range []string{"", "   ", "two words"} {
		if set, err := record(ctx, req.ID, bad); err == nil || set {
			t.Errorf("recorded %q: set=%v err=%v", bad, set, err)
		}
	}
	if set, err := record(ctx, req.ID, " OPS-7 "); err != nil || !set {
		t.Fatalf("record: set=%v err=%v", set, err)
	}
	if set, err := record(ctx, req.ID, "OPS-8"); err != nil || set {
		t.Fatalf("second record replaced the first: set=%v err=%v", set, err)
	}
	got, err := srv.store.GetAccessRequest(ctx, req.ID)
	if err != nil || got.TicketRef != "OPS-7" {
		t.Fatalf("ticket_ref = %q, %v", got.TicketRef, err)
	}
	logs, err := srv.store.ListAuditLogs(ctx, 50, 0, map[string]interface{}{"action": "access.ticket_link"})
	if err != nil {
		t.Fatal(err)
	}
	if len(logs) != 1 || logs[0].Resource != "access_request:"+req.ID || logs[0].Metadata["ticket_ref"] != "OPS-7" {
		t.Fatalf("audit = %+v", logs)
	}
}
