package api

import (
	"bytes"
	"errors"
	"io"
	"os"
	"reflect"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func decodeManifest(t *testing.T, src []byte) map[string]map[string]any {
	t.Helper()
	docs := map[string]map[string]any{}
	dec := yaml.NewDecoder(bytes.NewReader(src))
	for {
		var doc map[string]any
		err := dec.Decode(&doc)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatalf("manifest is not valid YAML: %v\n%s", err, src)
		}
		if doc == nil {
			continue
		}
		docs[doc["kind"].(string)] = doc
	}
	return docs
}

func dig(v any, path ...any) any {
	for _, p := range path {
		switch k := p.(type) {
		case string:
			m, _ := v.(map[string]any)
			v = m[k]
		case int:
			s, _ := v.([]any)
			if k >= len(s) {
				return nil
			}
			v = s[k]
		}
	}
	return v
}

func containerEnv(docs map[string]map[string]any) map[string]string {
	env := map[string]string{}
	for _, e := range dig(docs["Deployment"], "spec", "template", "spec", "containers", 0, "env").([]any) {
		m := e.(map[string]any)
		env[m["name"].(string)] = m["value"].(string)
	}
	return env
}

// The generated manifest carries the key, the gateway address and the name
// the gateway knows the cluster by, and pins the agent image to the release.
func TestBuildKubernetesAgentManifest(t *testing.T) {
	key := "-----BEGIN OPENSSH PRIVATE KEY-----\nAAAA\nBBBB\n-----END OPENSSH PRIVATE KEY-----"
	out := buildKubernetesAgentManifest("prod-eu", "gw.example.com", 2022, "1.5.1", key, "ssh-ed25519-cert-v01@openssh.com AAAA prod-eu", map[string]string{"environment": "staging"})
	docs := decodeManifest(t, []byte(out))
	for _, kind := range []string{"Namespace", "Secret", "ServiceAccount", "ClusterRole", "ClusterRoleBinding", "Deployment"} {
		if docs[kind] == nil {
			t.Errorf("manifest has no %s", kind)
		}
	}
	data := dig(docs["Secret"], "stringData").(map[string]any)
	if strings.TrimSpace(data["agent_key"].(string)) != key {
		t.Errorf("secret key = %q", data["agent_key"])
	}
	if data["agent_key-cert.pub"] != "ssh-ed25519-cert-v01@openssh.com AAAA prod-eu" {
		t.Errorf("secret cert = %q", data["agent_key-cert.pub"])
	}
	env := containerEnv(docs)
	want := map[string]string{"ORION_SERVER_HOST": "gw.example.com", "ORION_SERVER_PORT": "2022", "ORION_AGENT_NAME": "prod-eu", "ORION_AGENT_ENV": "staging", "ORION_KUBERNETES": "true"}
	for k, v := range want {
		if env[k] != v {
			t.Errorf("env %s = %q, want %q", k, env[k], v)
		}
	}
	if img := dig(docs["Deployment"], "spec", "template", "spec", "containers", 0, "image"); img != "ghcr.io/orion-belt-dev/orion-belt-agent:1.5.1" {
		t.Errorf("image = %v", img)
	}

	// Without the SSH CA there is no certificate; a dev build uses latest.
	plain := decodeManifest(t, []byte(buildKubernetesAgentManifest("lab", "10.0.0.1", 2222, "0.0.0", "KEY", "", nil)))
	if _, ok := dig(plain["Secret"], "stringData").(map[string]any)["agent_key-cert.pub"]; ok {
		t.Error("certificate written without the SSH CA")
	}
	if img := dig(plain["Deployment"], "spec", "template", "spec", "containers", 0, "image"); img != "ghcr.io/orion-belt-dev/orion-belt-agent:latest" {
		t.Errorf("dev image = %v", img)
	}
	if containerEnv(plain)["ORION_AGENT_ENV"] != "production" {
		t.Error("environment does not default to production")
	}
}

// The generated objects match deploy/kubernetes/orion-belt-agent.yaml apart
// from the values filled in per agent, so the two cannot drift apart.
func TestKubernetesAgentManifestMatchesDeployFile(t *testing.T) {
	shipped, err := os.ReadFile("../../deploy/kubernetes/orion-belt-agent.yaml")
	if err != nil {
		t.Fatal(err)
	}
	want := decodeManifest(t, shipped)
	got := decodeManifest(t, []byte(buildKubernetesAgentManifest("prod-eu", "orion-gateway.example.com", 2222, "", "KEY", "", nil)))

	for _, docs := range []map[string]map[string]any{want, got} {
		pod := dig(docs["Deployment"], "spec", "template").(map[string]any)
		delete(pod["metadata"].(map[string]any), "annotations")
		c := dig(pod, "spec", "containers", 0).(map[string]any)
		delete(c, "image")
		var env []any
		for _, e := range c["env"].([]any) {
			if e.(map[string]any)["name"] != "ORION_AGENT_ENV" {
				env = append(env, e)
			}
		}
		c["env"] = env
	}
	for _, kind := range []string{"ServiceAccount", "ClusterRole", "ClusterRoleBinding", "Deployment"} {
		if !reflect.DeepEqual(want[kind], got[kind]) {
			t.Errorf("%s differs from the shipped manifest:\nshipped:   %v\ngenerated: %v", kind, want[kind], got[kind])
		}
	}
}

func TestValidateAgentTunnels(t *testing.T) {
	got, err := validateAgentTunnels(map[string]string{"RDP": " 10.0.4.20:3389 ", "vnc": "off"})
	if err != nil || got["rdp"] != "10.0.4.20:3389" || got["vnc"] != "off" {
		t.Errorf("valid tunnels = %v, %v", got, err)
	}
	if got, err := validateAgentTunnels(map[string]string{"vnc": ""}); err != nil || len(got) != 0 {
		t.Errorf("empty address should keep the default: %v, %v", got, err)
	}
	if got, err := validateAgentTunnels(map[string]string{"rdp": "[fd00::4]:3389"}); err != nil || got["rdp"] != "[fd00::4]:3389" {
		t.Errorf("IPv6 = %v, %v", got, err)
	}
	for _, bad := range []map[string]string{
		{"ssh": "127.0.0.1:22"},
		{"rdp": "10.0.4.20"},
		{"rdp": ":3389"},
		{"vnc": "host:0"},
		{"vnc": "host:70000"},
		{"vnc": "host:vnc"},
		{"rdp": "a\"b:3389"},
		{"rdp": "a\nb:3389"},
	} {
		if _, err := validateAgentTunnels(bad); err == nil {
			t.Errorf("validateAgentTunnels(%q) accepted", bad)
		}
	}
}

// Relay addresses land in agent.yaml in a fixed order; none means the
// defaults, and no tunnels block at all.
func TestBuildAgentInstallScriptTunnels(t *testing.T) {
	script := buildAgentInstallScript("debian", "win-gw", "gw", 2222, "https://pkg", "1.5.1", "KEY", "", "", nil, false,
		map[string]string{"vnc": "off", "rdp": "10.0.4.20:3389"})
	if !strings.Contains(script, "  tunnels:\n    rdp: \"10.0.4.20:3389\"\n    vnc: \"off\"\n") {
		t.Errorf("tunnels block missing:\n%s", script)
	}
	if plain := buildAgentInstallScript("debian", "web", "gw", 2222, "https://pkg", "1.5.1", "KEY", "", "", nil, false, nil); strings.Contains(plain, "tunnels:") {
		t.Error("tunnels block written with no tunnels")
	}
}
