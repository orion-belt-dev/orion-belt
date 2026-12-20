package api

import (
	"net/http"
	"strings"
	"testing"

	"github.com/orion-belt-dev/orion-belt/pkg/common"
)

func TestCommandRulesCRUDIsAdminOnlyAndAudited(t *testing.T) {
	e := newEnv(t, nil)
	rule := map[string]any{"name": " web ", "machine_id": e.machine.ID, "allow": []string{"systemctl  status *"}}

	e.expect(e.do(http.MethodPost, "/api/v1/admin/command-rules", e.operatorKey, rule), http.StatusForbidden)
	e.expect(e.do(http.MethodPost, "/api/v1/admin/command-rules", e.adminKey, `{`), http.StatusBadRequest)
	for name, bad := range map[string]map[string]any{
		"no target":       {"name": "x", "allow": []string{"uptime"}},
		"unknown machine": {"name": "x", "machine_id": "nope", "allow": []string{"uptime"}},
		"metacharacters":  {"name": "x", "machine_id": e.machine.ID, "allow": []string{"uptime; id"}},
		"no patterns":     {"name": "x", "machine_id": e.machine.ID},
	} {
		if r := e.do(http.MethodPost, "/api/v1/admin/command-rules", e.adminKey, bad); r.code != http.StatusBadRequest {
			t.Errorf("%s: %d %s", name, r.code, r.body)
		}
	}

	r := e.do(http.MethodPost, "/api/v1/admin/command-rules", e.adminKey, rule)
	e.expect(r, http.StatusCreated)
	var created common.CommandRule
	r.json(t, &created)
	if created.ID == "" || created.Name != "web" || created.Allow[0] != "systemctl status *" || created.CreatedBy != e.admin.ID {
		t.Fatalf("created = %+v", created)
	}

	r = e.do(http.MethodGet, "/api/v1/admin/command-rules", e.operatorKey, nil)
	e.expect(r, http.StatusOK)
	var listed []common.CommandRule
	r.json(t, &listed)
	if len(listed) != 1 || listed[0].ID != created.ID {
		t.Errorf("list = %s", r.body)
	}
	e.expect(e.do(http.MethodGet, "/api/v1/admin/command-rules", e.aliceKey, nil), http.StatusForbidden)

	update := map[string]any{"name": "web", "machine_tags": map[string]string{"role": "web"}, "deny": []string{"rm *"}}
	e.expect(e.do(http.MethodPut, "/api/v1/admin/command-rules/"+created.ID, e.operatorKey, update), http.StatusForbidden)
	e.expect(e.do(http.MethodPut, "/api/v1/admin/command-rules/missing", e.adminKey, update), http.StatusNotFound)
	e.expect(e.do(http.MethodPut, "/api/v1/admin/command-rules/"+created.ID, e.adminKey, `{`), http.StatusBadRequest)
	e.expect(e.do(http.MethodPut, "/api/v1/admin/command-rules/"+created.ID, e.adminKey, map[string]any{"name": "web"}), http.StatusBadRequest)
	r = e.do(http.MethodPut, "/api/v1/admin/command-rules/"+created.ID, e.adminKey, update)
	e.expect(r, http.StatusOK)
	var updated common.CommandRule
	r.json(t, &updated)
	if updated.MachineID != "" || updated.MachineTags["role"] != "web" || updated.Allow != nil || updated.Deny[0] != "rm *" {
		t.Errorf("updated = %+v", updated)
	}

	e.expect(e.do(http.MethodDelete, "/api/v1/admin/command-rules/"+created.ID, e.operatorKey, nil), http.StatusForbidden)
	e.expect(e.do(http.MethodDelete, "/api/v1/admin/command-rules/"+created.ID, e.adminKey, nil), http.StatusOK)
	e.expect(e.do(http.MethodDelete, "/api/v1/admin/command-rules/"+created.ID, e.adminKey, nil), http.StatusNotFound)

	for _, action := range []string{"command_rule.create", "command_rule.update", "command_rule.delete"} {
		if !e.audited(action) {
			t.Errorf("%s not audited", action)
		}
	}
	if l := e.auditLogsFor("command_rule.update"); len(l) != 1 || l[0].Metadata["before"] == nil || l[0].Metadata["after"] == nil {
		t.Errorf("update audit = %+v", l)
	}
}

func TestCommandRuleCheck(t *testing.T) {
	e := newEnv(t, nil)
	e.expect(e.do(http.MethodPost, "/api/v1/admin/command-rules", e.adminKey,
		map[string]any{"name": "web", "machine_id": e.machine.ID, "allow": []string{"uptime"}}), http.StatusCreated)

	check := func(body map[string]any) map[string]any {
		t.Helper()
		r := e.do(http.MethodPost, "/api/v1/admin/command-rules/check", e.operatorKey, body)
		e.expect(r, http.StatusOK)
		return r.obj(t)
	}
	if got := check(map[string]any{"machine": "web-01", "command": "uptime"}); got["allowed"] != true {
		t.Errorf("allowed command: %v", got)
	}
	if got := check(map[string]any{"machine": e.machine.ID, "command": "id"}); got["allowed"] != false || !strings.Contains(got["reason"].(string), "allow list") {
		t.Errorf("refused command by machine ID: %v", got)
	}
	if got := check(map[string]any{"machine": "web-01"}); got["allowed"] != false || !strings.Contains(got["reason"].(string), "interactive") {
		t.Errorf("shell: %v", got)
	}
	e.expect(e.do(http.MethodPost, "/api/v1/admin/command-rules/check", e.operatorKey, map[string]any{"machine": "ghost"}), http.StatusNotFound)
	e.expect(e.do(http.MethodPost, "/api/v1/admin/command-rules/check", e.operatorKey, map[string]any{}), http.StatusBadRequest)
	if e.audited(common.ActionCommandDenied) {
		t.Error("a check must not be audited as a denial")
	}
}

// The console terminal and the file browser obey the same rules as the
// gateway.
func TestCommandRulesApplyToConsole(t *testing.T) {
	e := newEnv(t, nil)
	e.grant(e.alice, "root")
	var ran []string
	e.withAgentBridge(func(cmd string, _ []byte) (string, uint32) {
		ran = append(ran, cmd)
		return `{"path":"/","entries":[]}`, 0
	})
	e.expect(e.do(http.MethodPost, "/api/v1/admin/command-rules", e.adminKey,
		map[string]any{"name": "web", "machine_id": e.machine.ID, "allow": []string{"uptime"}}), http.StatusCreated)

	r := e.do(http.MethodGet, "/api/v1/terminal/ws?machine=web-01&user=root", e.aliceKey, nil)
	e.expect(r, http.StatusForbidden)
	if reason, _ := r.obj(t)["reason"].(string); !strings.Contains(reason, "interactive shells are not allowed") {
		t.Errorf("terminal reason = %s", r.body)
	}

	r = e.do(http.MethodGet, "/api/v1/files/list?machine=web-01&path=/", e.aliceKey, nil)
	if r.code < 400 || !strings.Contains(string(r.body), "shell special characters") {
		t.Errorf("file list = %d %s", r.code, r.body)
	}
	if len(ran) != 0 {
		t.Errorf("agent ran %v", ran)
	}
	denials := e.auditLogsFor(common.ActionCommandDenied)
	if len(denials) != 2 {
		t.Fatalf("denials = %d, want 2 (terminal, list without a retry)", len(denials))
	}
	for _, d := range denials {
		if d.UserID != e.alice.ID || d.Metadata["source"] != "web" {
			t.Errorf("denial = %+v", d)
		}
	}
}
