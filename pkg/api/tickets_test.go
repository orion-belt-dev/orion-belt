package api

import (
	"context"
	"net/http"
	"testing"

	"github.com/orion-belt-dev/orion-belt/pkg/common"
	"github.com/orion-belt-dev/orion-belt/pkg/plugin"
)

func TestTicketPolicy_ReadAndUpdate(t *testing.T) {
	e := newEnv(t, nil)

	got := e.do(http.MethodGet, "/api/v1/ticket-policy", e.aliceKey, nil)
	e.expect(got, http.StatusOK)
	if p := got.obj(t); p["required"] != false || p["pattern"] != nil {
		t.Fatalf("default policy = %v", p)
	}

	valid := map[string]any{
		"required":     true,
		"pattern":      `[A-Z]+-[0-9]+`,
		"url_template": "https://jira.example.com/browse/{ticket}",
	}
	e.expect(e.do(http.MethodPut, "/api/v1/admin/ticket-policy", e.operatorKey, valid), http.StatusForbidden)
	e.expect(e.do(http.MethodPut, "/api/v1/admin/ticket-policy", e.aliceKey, valid), http.StatusForbidden)
	e.expect(e.do(http.MethodPut, "/api/v1/admin/ticket-policy", e.adminKey, `{`), http.StatusBadRequest)
	for _, bad := range []map[string]any{
		{"pattern": "([unclosed"},
		{"url_template": "https://jira.example.com/browse/"},
		{"url_template": "javascript:alert({ticket})"},
	} {
		e.expect(e.do(http.MethodPut, "/api/v1/admin/ticket-policy", e.adminKey, bad), http.StatusBadRequest)
	}

	saved := e.do(http.MethodPut, "/api/v1/admin/ticket-policy", e.adminKey, valid)
	e.expect(saved, http.StatusOK)
	if p := saved.obj(t); p["required"] != true || p["updated_by"] != e.admin.ID || p["updated_at"] == nil {
		t.Fatalf("saved policy = %v", p)
	}
	if p := e.do(http.MethodGet, "/api/v1/ticket-policy", e.bobKey, nil).obj(t); p["pattern"] != `[A-Z]+-[0-9]+` {
		t.Fatalf("policy as read back = %v", p)
	}
	if meta := e.lastAudit("ticket_policy.update").Metadata; meta["required"] != true {
		t.Fatalf("audit metadata = %v", meta)
	}
}

// With a required ticket, requests without one, or with one in the wrong
// format, are refused before anything is stored; the reference then travels
// with the request, its audit entry and both plugin hooks.
func TestAccessRequests_TicketReference(t *testing.T) {
	e := newEnv(t, nil)
	rec := &hookRecorder{}
	if err := e.plugins.Register(rec); err != nil {
		t.Fatal(err)
	}
	create := func(body map[string]any) resp {
		base := map[string]any{"machine_id": e.machine.ID, "remote_users": []string{"root"}, "reason": "change"}
		for k, v := range body {
			base[k] = v
		}
		return e.do(http.MethodPost, "/api/v1/access-requests", e.aliceKey, base)
	}

	// No policy: a reference is optional but still checked for junk.
	e.expect(create(map[string]any{"ticket_ref": "has space"}), http.StatusBadRequest)
	if r := create(nil); r.code != http.StatusCreated || r.obj(t)["ticket_ref"] != nil {
		t.Fatalf("request without ticket = %d %s", r.code, r.body)
	}

	e.expect(e.do(http.MethodPut, "/api/v1/admin/ticket-policy", e.adminKey,
		map[string]any{"required": true, "pattern": `CHG-[0-9]+`}), http.StatusOK)

	missing := create(nil)
	e.expect(missing, http.StatusBadRequest)
	if missing.obj(t)["code"] != "invalid" {
		t.Fatalf("missing ticket answer = %s", missing.body)
	}
	e.expect(create(map[string]any{"ticket_ref": "OPS-1"}), http.StatusBadRequest)
	e.expect(create(map[string]any{"ticket_ref": "xCHG-1"}), http.StatusBadRequest) // the pattern is anchored

	r := create(map[string]any{"ticket_ref": "  CHG-77 "})
	e.expect(r, http.StatusCreated)
	created := r.obj(t)
	id := created["id"].(string)
	if created["ticket_ref"] != "CHG-77" {
		t.Fatalf("ticket_ref = %v", created["ticket_ref"])
	}
	if got := e.do(http.MethodGet, "/api/v1/access-requests/"+id, e.aliceKey, nil).obj(t); got["ticket_ref"] != "CHG-77" {
		t.Fatalf("stored ticket_ref = %v", got["ticket_ref"])
	}
	if meta := e.lastAudit("access.request").Metadata; meta["ticket_ref"] != "CHG-77" {
		t.Fatalf("audit metadata = %v", meta)
	}

	requested := rec.received(plugin.HookAccessRequest)
	last := requested[len(requested)-1].Data
	if last["ticket_ref"] != "CHG-77" || last["username"] != "alice" || last["machine_name"] != "web-01" ||
		last["access_type"] != "both" || last["request_id"] != id {
		t.Fatalf("access_request hook data = %v", last)
	}

	e.expect(e.do(http.MethodPost, "/api/v1/admin/access-requests/"+id+"/approve", e.adminKey, nil), http.StatusOK)
	granted := rec.received(plugin.HookAccessGranted)
	if len(granted) != 1 {
		t.Fatalf("access_granted hooks = %d", len(granted))
	}
	if d := granted[0].Data; d["ticket_ref"] != "CHG-77" || d["reviewer_username"] != "admin" || d["reviewer_id"] != e.admin.ID {
		t.Fatalf("access_granted hook data = %v", d)
	}
}

// SetAccessRequestTicket links a ticket only to a request that has none.
func TestStore_SetAccessRequestTicket(t *testing.T) {
	e := newEnv(t, nil)
	ctx := context.Background()
	plain := common.NewAccessRequest(e.alice.ID, e.machine.ID, []string{"root"}, "x", 60)
	given := common.NewAccessRequest(e.alice.ID, e.machine.ID, []string{"root"}, "x", 60)
	given.TicketRef = "CHG-1"
	for _, r := range []*common.AccessRequest{plain, given} {
		if err := e.store.CreateAccessRequest(ctx, r); err != nil {
			t.Fatal(err)
		}
	}

	if set, err := e.store.SetAccessRequestTicket(ctx, plain.ID, "OPS-9"); err != nil || !set {
		t.Fatalf("first link: set=%v err=%v", set, err)
	}
	if set, err := e.store.SetAccessRequestTicket(ctx, plain.ID, "OPS-10"); err != nil || set {
		t.Fatalf("second link replaced the first: set=%v err=%v", set, err)
	}
	if set, _ := e.store.SetAccessRequestTicket(ctx, given.ID, "OPS-11"); set {
		t.Fatal("a requester's ticket was replaced")
	}
	if set, _ := e.store.SetAccessRequestTicket(ctx, "missing", "OPS-12"); set {
		t.Fatal("linked a ticket to a request that does not exist")
	}
	got, err := e.store.GetAccessRequest(ctx, plain.ID)
	if err != nil || got.TicketRef != "OPS-9" {
		t.Fatalf("stored ticket %q err=%v", got.TicketRef, err)
	}
}
