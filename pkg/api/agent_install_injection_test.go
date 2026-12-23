package api

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// Shell and YAML syntax in a request is refused before anything is registered.
func TestAgentInstallScript_RejectsInjection(t *testing.T) {
	e := newEnv(t, nil)
	const path = "/api/v1/admin/agents/install-script"
	cases := map[string]map[string]any{
		"name command substitution":    {"name": "$(id)"},
		"name backticks":               {"name": "`id`"},
		"name expansion":               {"name": "a${IFS}b"},
		"name separator":               {"name": "a;id"},
		"name leading dash":            {"name": "-rf"},
		"url command substitution":     {"package_base_url": "https://example.com/$(id)"},
		"url backticks":                {"package_base_url": "https://example.com/`id`"},
		"url quote":                    {"package_base_url": "https://example.com/'x"},
		"url newline":                  {"package_base_url": "https://example.com/\nid"},
		"url scheme":                   {"package_base_url": "file:///srv/packages"},
		"url without host":             {"package_base_url": "https://:8080/x"},
		"url query":                    {"package_base_url": "https://example.com/?a=b"},
		"url bad escape":               {"package_base_url": "https://example.com/%zz"},
		"version command substitution": {"version": "1.8.0$(id)"},
		"version backticks":            {"version": "1.8.0`id`"},
		"version newline":              {"version": "1.8.0\nid"},
		"tag name heredoc":             {"tags": map[string]string{"env\nORION_AGENT_YAML\nid\n#": "prod"}},
		"kubernetes version":           {"target": "kubernetes", "version": "1.8.0\n          command: [\"/bin/id\"]"},
		"kubernetes unused url":        {"target": "kubernetes", "package_base_url": "$(id)"},
	}
	for label, fields := range cases {
		t.Run(label, func(t *testing.T) {
			body := map[string]any{"name": "inject-01", "os": "debian", "gateway_host": "gw.example.com", "package_base_url": "https://pkg.example.com"}
			for k, v := range fields {
				body[k] = v
			}
			if r := e.do("POST", path, e.operatorKey, body); r.code != 400 {
				t.Errorf("status = %d, want 400: %s", r.code, r.body)
			}
			if m, _ := e.store.GetMachineByName(context.Background(), body["name"].(string)); m != nil {
				t.Error("refused request registered a machine")
			}
		})
	}
}

func TestAgentInstallScript_AcceptsOrdinaryValues(t *testing.T) {
	e := newEnv(t, nil)
	cases := []map[string]any{
		{"name": "db_01.eu-west", "version": "v1.8.0"},
		{"name": "rc-01", "version": "1.9.0-rc.1", "package_base_url": "http://127.0.0.1:8765/"},
		{"name": "snap-01", "version": "1.3.0-SNAPSHOT-73ed19e", "package_base_url": "http://[fd00::4]:8765/dist"},
		{"name": "tag-01", "tags": map[string]string{"cost center": "R&D", "équipe": "réseau"}},
	}
	for _, fields := range cases {
		body := map[string]any{"os": "debian", "gateway_host": "gw.example.com", "package_base_url": "https://pkg.example.com"}
		for k, v := range fields {
			body[k] = v
		}
		if r := e.do("POST", "/api/v1/admin/agents/install-script", e.operatorKey, body); r.code != 201 {
			t.Errorf("%v: status = %d: %s", fields, r.code, r.body)
		}
	}
}

// The builders stay safe on their own, whatever validation runs before them:
// the lines carrying request values print them literally under bash and run
// nothing, and agent.yaml holds them as plain strings.
func TestBuildAgentInstallScript_QuotesHostileValues(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("no bash")
	}
	const hostile = "a'b\"$(touch pwned)`touch pwned`\nORION_AGENT_YAML\ntouch pwned\n#"
	script := buildAgentInstallScript("debian", hostile, hostile, 2222, hostile, hostile, "KEY", "", "", map[string]string{hostile: hostile}, false, nil)

	between := func(from, to string) string {
		t.Helper()
		_, rest, ok := strings.Cut(script, from)
		body, _, ok2 := strings.Cut(rest, to)
		if !ok || !ok2 {
			t.Fatalf("script has no section between %q and %q", from, to)
		}
		return body
	}
	dir := t.TempDir()
	run := func(src string) string {
		t.Helper()
		cmd := exec.Command(bash, "-euc", src)
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%v\n%s\n%s", err, out, src)
		}
		return string(out)
	}

	assigns := "PKG_BASE=" + between("\nPKG_BASE=", "\nORION_RELEASE_FPR=")
	if got := run(assigns + "\nprintf '%s|%s' \"$PKG_BASE\" \"$VERSION\""); got != hostile+"|"+hostile {
		t.Errorf("PKG_BASE|VERSION = %q", got)
	}
	if got := run("echo " + between("\necho\necho ", "\necho \"It should appear")); got != "Agent configured as "+hostile+"\n" {
		t.Errorf("closing message = %q", got)
	}
	if _, err := os.Stat(filepath.Join(dir, "pwned")); err == nil {
		t.Error("a request value ran as a command")
	}

	body := between("<<'ORION_AGENT_YAML'\n", "\nORION_AGENT_YAML\n")
	var cfg struct {
		Server struct{ Host string }
		Agent  struct {
			Name string
			Tags map[string]string
		}
		Auth map[string]any
	}
	if err := yaml.Unmarshal([]byte(body), &cfg); err != nil {
		t.Fatalf("agent.yaml: %v\n%s", err, body)
	}
	if cfg.Server.Host != hostile || cfg.Agent.Name != hostile || cfg.Agent.Tags[hostile] != hostile || cfg.Auth == nil {
		t.Errorf("agent.yaml = %+v", cfg)
	}
	if header := between("\n# Configures this host as agent ", " and joins the gateway."); strings.Contains(header, "\n") {
		t.Errorf("header comment spans lines: %q", header)
	}
}

func TestBuildKubernetesAgentManifest_QuotesHostileValues(t *testing.T) {
	const hostile = "1.8.0\n          command: [\"/bin/id\"]\n---\nkind: Pod"
	docs := decodeManifest(t, []byte(buildKubernetesAgentManifest(hostile, hostile, 2222, hostile, "KEY", "", map[string]string{"environment": hostile})))
	c := dig(docs["Deployment"], "spec", "template", "spec", "containers", 0).(map[string]any)
	if c["image"] != "ghcr.io/orion-belt-dev/orion-belt-agent:"+hostile || c["command"] != nil || docs["Pod"] != nil {
		t.Errorf("container = %v", c)
	}
	env := containerEnv(docs)
	if env["ORION_AGENT_NAME"] != hostile || env["ORION_SERVER_HOST"] != hostile || env["ORION_AGENT_ENV"] != hostile {
		t.Errorf("env = %v", env)
	}
}
