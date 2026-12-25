package common

import (
	"testing"
)

func TestMachineStates(t *testing.T) {
	cases := []struct {
		state                  string
		valid, agent, sessions bool
	}{
		{MachineStateActive, true, true, true},
		{MachineStatePaused, true, true, false},
		{MachineStateRevoked, true, false, false},
		{MachineStateArchived, true, false, false},
		{"", false, true, true},
		{"from-a-newer-version", false, false, false},
	}
	for _, tc := range cases {
		m := &Machine{AdminState: tc.state}
		if ValidMachineState(tc.state) != tc.valid || m.AgentAllowed() != tc.agent || m.SessionsAllowed() != tc.sessions {
			t.Errorf("%q: valid=%v agent=%v sessions=%v", tc.state, ValidMachineState(tc.state), m.AgentAllowed(), m.SessionsAllowed())
		}
	}
}
