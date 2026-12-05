package api

import (
	"fmt"
	"net/http"
	"sync"
	"testing"
)

func capabilityBody(e *env, name string, version int) map[string]any {
	body := map[string]any{
		"name":        name,
		"description": "Restart the payments daemon after a config push",
		"targets": []map[string]any{
			{
				"machine_id":   e.machine.ID,
				"access_type":  "ssh",
				"remote_users": []string{"deploy"},
				"commands":     []string{"sudo systemctl restart payments"},
			},
			{"machine_tags": map[string]string{"env": "prod"}, "access_type": "rdp"},
		},
		"relationships": []string{"grant", "tag"},
	}
	if version > 0 {
		body["version"] = version
	}
	return body
}

func TestCapabilityDefinitions_Lifecycle(t *testing.T) {
	e := newEnv(t, nil)
	const base = "/api/v1/admin/capability-definitions"

	// Writing is for admins and operators; reading is for anyone signed in.
	e.expect(e.do(http.MethodPost, base, e.aliceKey, capabilityBody(e, "Restart payments", 0)), http.StatusForbidden)
	e.expect(e.do(http.MethodPost, base, e.adminKey, `{`), http.StatusBadRequest)
	bad := capabilityBody(e, "Bad", 0)
	bad["targets"] = []map[string]any{{"machine_id": "no-such-machine", "access_type": "ssh", "remote_users": []string{"root"}}}
	e.expect(e.do(http.MethodPost, base, e.adminKey, bad), http.StatusBadRequest)
	bad["targets"] = []map[string]any{{"machine_id": e.machine.ID, "access_type": "ssh"}}
	e.expect(e.do(http.MethodPost, base, e.adminKey, bad), http.StatusBadRequest)

	created := e.do(http.MethodPost, base, e.operatorKey, capabilityBody(e, "Restart payments", 0))
	e.expect(created, http.StatusCreated)
	def := created.obj(t)
	id, _ := def["id"].(string)
	if def["version"] != float64(1) || def["created_by"] != e.operator.ID || id == "" {
		t.Fatalf("created = %v", def)
	}
	if !e.audited("capability.create") {
		t.Fatal("create not audited")
	}
	// Names are unique among live definitions, ignoring case.
	e.expect(e.do(http.MethodPost, base, e.adminKey, capabilityBody(e, "restart PAYMENTS", 0)), http.StatusConflict)

	list := e.do(http.MethodGet, "/api/v1/capability-definitions", e.aliceKey, nil)
	e.expect(list, http.StatusOK)
	if l := list.list(t); len(l) != 1 || l[0]["name"] != "Restart payments" {
		t.Fatalf("list = %v", l)
	}
	e.expect(e.do(http.MethodGet, "/api/v1/capability-definitions/nope", e.aliceKey, nil), http.StatusNotFound)

	// An edit must name the version it was based on.
	edit := capabilityBody(e, "Restart payments", 0)
	e.expect(e.do(http.MethodPut, base+"/"+id, e.adminKey, edit), http.StatusBadRequest)
	e.expect(e.do(http.MethodPut, base+"/nope", e.adminKey, capabilityBody(e, "x", 1)), http.StatusNotFound)

	// Saving the same content adds no version.
	same := e.do(http.MethodPut, base+"/"+id, e.adminKey, capabilityBody(e, "Restart payments", 1))
	e.expect(same, http.StatusOK)
	if same.obj(t)["version"] != float64(1) || e.audited("capability.update") {
		t.Fatal("a no-op edit made a version")
	}

	edit = capabilityBody(e, "Restart payments service", 1)
	edit["description"] = "Now with a health check"
	updated := e.do(http.MethodPut, base+"/"+id, e.adminKey, edit)
	e.expect(updated, http.StatusOK)
	if u := updated.obj(t); u["version"] != float64(2) || u["updated_by"] != e.admin.ID || u["created_by"] != e.operator.ID {
		t.Fatalf("updated = %v", u)
	}
	// A second edit based on version 1 is stale.
	e.expect(e.do(http.MethodPut, base+"/"+id, e.adminKey, capabilityBody(e, "Other", 1)), http.StatusConflict)

	versions := e.do(http.MethodGet, "/api/v1/capability-definitions/"+id+"/versions", e.bobKey, nil)
	e.expect(versions, http.StatusOK)
	if v := versions.list(t); len(v) != 2 || v[0]["version"] != float64(2) || v[1]["name"] != "Restart payments" {
		t.Fatalf("versions = %v", v)
	}
	e.expect(e.do(http.MethodGet, "/api/v1/capability-definitions/nope/versions", e.bobKey, nil), http.StatusNotFound)
	v1 := e.do(http.MethodGet, "/api/v1/capability-definitions/"+id+"/versions/1", e.bobKey, nil)
	e.expect(v1, http.StatusOK)
	if v := v1.obj(t); v["description"] != "Restart the payments daemon after a config push" {
		t.Fatalf("v1 = %v", v)
	}
	e.expect(e.do(http.MethodGet, "/api/v1/capability-definitions/"+id+"/versions/0", e.bobKey, nil), http.StatusBadRequest)
	e.expect(e.do(http.MethodGet, "/api/v1/capability-definitions/"+id+"/versions/9", e.bobKey, nil), http.StatusNotFound)

	// Archiving hides the definition but keeps every version resolvable.
	e.expect(e.do(http.MethodDelete, base+"/"+id, e.aliceKey, nil), http.StatusForbidden)
	archived := e.do(http.MethodDelete, base+"/"+id, e.adminKey, nil)
	e.expect(archived, http.StatusOK)
	if archived.obj(t)["archived_at"] == nil || !e.audited("capability.archive") {
		t.Fatal("archive not recorded")
	}
	e.expect(e.do(http.MethodDelete, base+"/"+id, e.adminKey, nil), http.StatusOK)
	if n := len(e.auditLogsFor("capability.archive")); n != 1 {
		t.Fatalf("archiving twice audited %d times", n)
	}
	e.expect(e.do(http.MethodDelete, base+"/nope", e.adminKey, nil), http.StatusNotFound)
	e.expect(e.do(http.MethodPut, base+"/"+id, e.adminKey, capabilityBody(e, "Restart payments service", 2)), http.StatusConflict)
	if l := e.do(http.MethodGet, "/api/v1/capability-definitions", e.aliceKey, nil).list(t); len(l) != 0 {
		t.Fatalf("archived definition still listed: %v", l)
	}
	if l := e.do(http.MethodGet, "/api/v1/capability-definitions?archived=true", e.aliceKey, nil).list(t); len(l) != 1 {
		t.Fatalf("archived=true list = %v", l)
	}
	e.expect(e.do(http.MethodGet, "/api/v1/capability-definitions/"+id+"/versions/1", e.aliceKey, nil), http.StatusOK)
	// The name is free again once archived.
	e.expect(e.do(http.MethodPost, base, e.adminKey, capabilityBody(e, "Restart payments service", 0)), http.StatusCreated)
}

// Two edits racing from the same version: exactly one wins.
func TestCapabilityDefinitions_ConcurrentEdits(t *testing.T) {
	e := newEnv(t, nil)
	const base = "/api/v1/admin/capability-definitions"
	created := e.do(http.MethodPost, base, e.adminKey, capabilityBody(e, "Read logs", 0))
	e.expect(created, http.StatusCreated)
	id := created.obj(t)["id"].(string)

	const n = 6
	codes := make([]int, n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Go(func() {
			codes[i] = e.do(http.MethodPut, base+"/"+id, e.adminKey, capabilityBody(e, fmt.Sprintf("Read logs %d", i), 1)).code
		})
	}
	wg.Wait()
	ok := 0
	for _, c := range codes {
		switch c {
		case http.StatusOK:
			ok++
		case http.StatusConflict:
		default:
			t.Fatalf("unexpected status %d", c)
		}
	}
	if ok != 1 {
		t.Fatalf("%d edits from the same version succeeded, want 1 (%v)", ok, codes)
	}
	if v := e.do(http.MethodGet, "/api/v1/capability-definitions/"+id+"/versions", e.adminKey, nil).list(t); len(v) != 2 {
		t.Fatalf("versions = %d, want 2", len(v))
	}
}
