package common

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestGlobMatch(t *testing.T) {
	cases := []struct {
		p, s string
		want bool
	}{
		{"systemctl restart app", "systemctl restart app", true},
		{"systemctl restart app", "systemctl restart app2", false},
		{"systemctl status *", "systemctl status nginx", true},
		{"systemctl status *", "systemctl status ", true},
		{"systemctl status *", "systemctl stop nginx", false},
		{"*", "anything at all", true},
		{"journalctl -u * --since *", "journalctl -u app --since today", true},
		{"journalctl -u * --since *", "journalctl -u app", false},
		{"a*a", "a", false},
		{"a*a", "aa", true},
		{"*.log", "tail x.log", true},
	}
	for _, c := range cases {
		if got := globMatch(c.p, c.s); got != c.want {
			t.Errorf("globMatch(%q, %q) = %v", c.p, c.s, got)
		}
	}
}

var (
	web      = &Machine{ID: "m-web", Tags: map[string]string{"env": "prod", "role": "web"}}
	lab      = &Machine{ID: "m-lab", Tags: map[string]string{"env": "lab"}}
	allowWeb = &CommandRule{ID: "r-allow", MachineTags: map[string]string{"role": "web"},
		Allow: []string{"systemctl restart app", "systemctl status *"}}
	denyProd = &CommandRule{ID: "r-deny", MachineTags: map[string]string{"env": "prod"}, Deny: []string{"rm *", "shutdown*"}}
	denyLab  = &CommandRule{ID: "r-lab", MachineID: "m-lab", Deny: []string{"rm *"}}
)

func TestCheckCommandAllowList(t *testing.T) {
	rules := []*CommandRule{allowWeb}
	ok := []string{"systemctl restart app", "  systemctl   restart  app ", "systemctl status nginx"}
	for _, c := range ok {
		if d := CheckCommand(rules, web, c, false); !d.Allowed {
			t.Errorf("%q refused: %s", c, d.Reason)
		}
	}
	refused := map[string]string{
		"systemctl stop app":               "allow list",
		"systemctl restart app; rm -rf /":  "special characters",
		"systemctl restart app && id":      "special characters",
		"systemctl status $(id)":           "special characters",
		"systemctl status `id`":            "special characters",
		"systemctl status x > /etc/passwd": "special characters",
		"systemctl status 'x'":             "special characters",
		"systemctl status *":               "special characters",
		"systemctl restart app\nid":        "special characters",
		"systemctl status x\\":             "special characters",
		"":                                 "allow list",
	}
	for c, why := range refused {
		d := CheckCommand(rules, web, c, false)
		if d.Allowed || !strings.Contains(d.Reason, why) || len(d.RuleIDs) != 1 || d.RuleIDs[0] != "r-allow" {
			t.Errorf("%q: %+v, want refusal about %q", c, d, why)
		}
	}
	if d := CheckCommand(rules, web, "", true); d.Allowed || !strings.Contains(d.Reason, "interactive") {
		t.Errorf("interactive shell under an allow list: %+v", d)
	}
	if d := CheckCommand(rules, lab, "anything; goes", false); !d.Allowed {
		t.Errorf("rule applied to a machine it does not select: %+v", d)
	}
	if d := CheckCommand(rules, lab, "", true); !d.Allowed {
		t.Errorf("shell refused on an unrestricted machine: %+v", d)
	}
}

func TestCheckCommandDenyList(t *testing.T) {
	rules := []*CommandRule{denyProd, denyLab}
	for _, c := range []string{"rm -rf /", "ls; rm -rf /", "ls && rm x", "ls | rm x", "(rm x)", "/bin/rm -rf /", "shutdown -h now", "true & rm x"} {
		d := CheckCommand(rules, web, c, false)
		if d.Allowed || !strings.Contains(d.Reason, "deny pattern") || d.RuleIDs[0] != "r-deny" {
			t.Errorf("%q: %+v", c, d)
		}
	}
	for _, c := range []string{"echo $(rm x)", "echo `rm x`"} {
		if d := CheckCommand(rules, web, c, false); d.Allowed || !strings.Contains(d.Reason, "substitution") {
			t.Errorf("%q: %+v", c, d)
		}
	}
	for _, c := range []string{"ls -la", "echo rm", "firm x", "uptime > /tmp/x"} {
		if d := CheckCommand(rules, web, c, false); !d.Allowed {
			t.Errorf("%q refused: %+v", c, d)
		}
	}
	if d := CheckCommand(rules, web, "", true); !d.Allowed {
		t.Errorf("deny-only rules must not refuse shells: %+v", d)
	}
	if d := CheckCommand(rules, lab, "rm x", false); d.Allowed || d.RuleIDs[0] != "r-lab" {
		t.Errorf("machine_id rule: %+v", d)
	}
}

func TestCheckCommandDenyWinsOverAllow(t *testing.T) {
	allowAll := &CommandRule{ID: "r-all", MachineID: "m-web", Allow: []string{"rm *", "ls"}}
	d := CheckCommand([]*CommandRule{allowAll, denyProd}, web, "rm -rf /tmp/x", false)
	if d.Allowed || d.RuleIDs[0] != "r-deny" {
		t.Errorf("deny must win: %+v", d)
	}
	if d := CheckCommand([]*CommandRule{allowAll, denyProd}, web, "ls", false); !d.Allowed {
		t.Errorf("allowed command refused: %+v", d)
	}
	if d := CheckCommand(nil, web, "", true); !d.Allowed {
		t.Errorf("no rules: %+v", d)
	}
}

func TestCommandRuleValidate(t *testing.T) {
	good := CommandRule{Name: " web ", MachineTags: map[string]string{"role": "web"}, Allow: []string{" systemctl  status * ", "systemctl status *", ""}}
	good.Normalize()
	if err := good.Validate(); err != nil {
		t.Fatal(err)
	}
	if good.Name != "web" || len(good.Allow) != 1 || good.Allow[0] != "systemctl status *" {
		t.Errorf("normalized = %+v", good)
	}
	bad := map[string]CommandRule{
		"no name":       {MachineID: "m", Deny: []string{"rm *"}},
		"both targets":  {Name: "x", MachineID: "m", MachineTags: map[string]string{"a": "b"}, Deny: []string{"rm *"}},
		"no target":     {Name: "x", Deny: []string{"rm *"}},
		"empty tag":     {Name: "x", MachineTags: map[string]string{"a": " "}, Deny: []string{"rm *"}},
		"no patterns":   {Name: "x", MachineID: "m"},
		"meta":          {Name: "x", MachineID: "m", Allow: []string{"ls; id"}},
		"long pattern":  {Name: "x", MachineID: "m", Allow: []string{strings.Repeat("a", MaxCommandPatternBytes+1)}},
		"long name":     {Name: strings.Repeat("n", MaxCommandRuleName+1), MachineID: "m", Deny: []string{"x"}},
		"many patterns": {Name: "x", MachineID: "m", Deny: make([]string, MaxCommandPatterns+1)},
	}
	for i := range bad["many patterns"].Deny {
		bad["many patterns"].Deny[i] = "x"
	}
	for name, r := range bad {
		if r.Validate() == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	empty := CommandRule{MachineTags: map[string]string{}}
	empty.Normalize()
	if empty.MachineTags != nil {
		t.Error("empty tags not cleared")
	}
	if (&CommandRule{MachineTags: map[string]string{}}).Matches(web) || (&CommandRule{MachineID: "x"}).Matches(nil) {
		t.Error("rule without a target matched")
	}
}

type ruleLister struct {
	rules []*CommandRule
	err   error
}

func (l ruleLister) ListCommandRules(context.Context) ([]*CommandRule, error) { return l.rules, l.err }

func TestCheckCommandRulesFailsClosed(t *testing.T) {
	ctx := context.Background()
	if d := CheckCommandRules(ctx, ruleLister{err: errors.New("down")}, web, "uptime", false); d.Allowed || !strings.Contains(d.Reason, "could not be read") {
		t.Errorf("read failure: %+v", d)
	}
	if d := CheckCommandRules(ctx, ruleLister{rules: []*CommandRule{allowWeb}}, web, "uptime", false); d.Allowed {
		t.Errorf("rules ignored: %+v", d)
	}
	if d := CheckCommandRules(ctx, ruleLister{}, web, "uptime", false); !d.Allowed {
		t.Errorf("no rules: %+v", d)
	}
}

func TestNewCommandDeniedAudit(t *testing.T) {
	m := &Machine{ID: "m1", Name: "web-01"}
	long := strings.Repeat("x", maxAuditedCommand+10)
	l := NewCommandDeniedAudit("u1", m, "root", long, "ssh", "192.0.2.1", CommandDecision{Reason: "nope", RuleIDs: []string{"r1"}})
	if l.Action != ActionCommandDenied || l.Resource != "machine:m1" || l.IPAddress != "192.0.2.1" ||
		len(l.Metadata["command"].(string)) != maxAuditedCommand || l.Metadata["interactive"] != false || l.Metadata["reason"] != "nope" {
		t.Errorf("entry = %+v", l)
	}
	l = NewCommandDeniedAudit("u1", m, "root", "", "web", "", CommandDecision{Reason: "shell"})
	if l.Metadata["interactive"] != true || l.Metadata["rule_ids"] == nil {
		t.Errorf("shell entry = %+v", l.Metadata)
	}
}
