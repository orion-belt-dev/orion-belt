package common

import (
	"testing"
)

func TestIsAgentControlCommand(t *testing.T) {
	for cmd, want := range map[string]bool{
		"orion:update x y": true, " \torion:info": true, "\norion:drain": true,
		"": false, "echo orion:info": false, "orion-belt-agent": false,
	} {
		if IsAgentControlCommand(cmd) != want {
			t.Errorf("IsAgentControlCommand(%q) = %v", cmd, !want)
		}
	}
}
