package sdk

import (
	"encoding/json"
	"strings"
	"testing"
)

// A cluster request sends the target and leaves out the host-only fields; a
// host request carries its relay settings.
func TestAgentInstallScriptRequestEncoding(t *testing.T) {
	kube, err := json.Marshal(AgentInstallScriptRequest{Name: "prod-eu", Target: "kubernetes", GatewayHost: "gw.example.com"})
	if err != nil {
		t.Fatal(err)
	}
	got := string(kube)
	if !strings.Contains(got, `"target":"kubernetes"`) || strings.Contains(got, `"os"`) || strings.Contains(got, `"package_base_url"`) || strings.Contains(got, `"tunnels"`) {
		t.Errorf("kubernetes request = %s", got)
	}

	host, err := json.Marshal(AgentInstallScriptRequest{Name: "office-gw", OS: "debian", GatewayHost: "gw", PackageBaseURL: "https://pkgs.orion-belt.dev",
		Tunnels: map[string]string{"rdp": "10.20.4.17:3389", "vnc": "off"}})
	if err != nil {
		t.Fatal(err)
	}
	got = string(host)
	if !strings.Contains(got, `"tunnels":{"rdp":"10.20.4.17:3389","vnc":"off"}`) || strings.Contains(got, `"target"`) {
		t.Errorf("host request = %s", got)
	}
}

func TestAgentInstallScriptResponseDecodesManifest(t *testing.T) {
	var resp AgentInstallScriptResponse
	payload := `{"target":"kubernetes","manifest":"apiVersion: v1\n","machine_id":"m1","filename":"orion-belt-agent-prod-eu.yaml"}`
	if err := json.Unmarshal([]byte(payload), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Target != "kubernetes" || resp.Manifest != "apiVersion: v1\n" || resp.Script != "" || resp.Filename != "orion-belt-agent-prod-eu.yaml" {
		t.Errorf("response = %+v", resp)
	}
}
