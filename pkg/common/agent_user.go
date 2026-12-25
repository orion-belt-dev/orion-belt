package common

import (
	"fmt"
	"strings"
)

// AgentEmailDomain is the reserved email domain of synthetic agent accounts,
// the user rows the legacy (non-CA) registration path creates so an agent can
// authenticate as the machine it serves. It is not a deliverable address, so a
// user whose email is in it is an agent and never a person. Keeping the domain
// in one place is what lets a machine delete tell its own agent account apart
// from a human account, and refuse to remove the latter.
const AgentEmailDomain = "agent.orion-belt"

// AgentUserEmail is the email a synthetic agent account for name is created
// with. The three registration paths (API, install script, server CLI) all
// use it, so IsSyntheticAgentUser recognizes every agent they make.
func AgentUserEmail(name string) string {
	return fmt.Sprintf("%s@%s", name, AgentEmailDomain)
}

// IsSyntheticAgentUser reports whether u is a synthetic agent account: its
// email is in the reserved agent domain and it is not an admin. Only such an
// account is removed along with the machine whose agent_id names it; a human
// account an agent_id was pointed at is left alone.
func IsSyntheticAgentUser(u *User) bool {
	return u != nil && !u.IsAdmin &&
		strings.HasSuffix(strings.ToLower(strings.TrimSpace(u.Email)), "@"+AgentEmailDomain)
}
