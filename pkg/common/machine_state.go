package common

import "slices"

// Admin states of a machine. They record an admin's decision and only an
// admin action changes them. Machine.IsActive is separate: it says whether
// the machine takes sessions right now, so it is also false while the agent is
// merely offline.
const (
	MachineStateActive = "active"
	// MachineStatePaused blocks new sessions. The agent stays connected, so
	// resuming takes effect at once.
	MachineStatePaused = "paused"
	// MachineStateRevoked and MachineStateArchived also refuse the agent.
	MachineStateRevoked  = "revoked"
	MachineStateArchived = "archived"
)

// ValidMachineState reports whether state is a known admin state.
func ValidMachineState(state string) bool {
	return slices.Contains([]string{MachineStateActive, MachineStatePaused, MachineStateRevoked, MachineStateArchived}, state)
}

// AgentAllowed reports whether the machine's agent may connect. A state this
// version does not know is refused; an unset one is active.
func (m *Machine) AgentAllowed() bool {
	return MachineStateAllowsAgent(m.AdminState)
}

// MachineStateAllowsAgent is AgentAllowed for a bare state.
func MachineStateAllowsAgent(state string) bool {
	return state == "" || state == MachineStateActive || state == MachineStatePaused
}

// SessionsAllowed reports whether an admin lets users open sessions on the
// machine, whether or not its agent is connected.
func (m *Machine) SessionsAllowed() bool {
	return m.AdminState == "" || m.AdminState == MachineStateActive
}
