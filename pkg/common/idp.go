package common

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"
)

// Limits on an identity-provider group mapping.
const (
	MaxIdPGroupLength = 255
	// MaxIdPGroups caps how many groups are read from one login's claim; a
	// claim longer than this is cut, not refused.
	MaxIdPGroups = 1000
)

// IdPGroupMapping turns membership of an identity-provider group into Orion
// Belt access: a role, a machine grant, or both. Members get it when they
// sign in through the provider and lose it once a sign-in stops listing
// the group.
type IdPGroupMapping struct {
	ID string `json:"id"`
	// Group is the group name exactly as the provider's groups claim lists
	// it.
	Group string `json:"group"`
	// Role, when set, is given to members. With several matching mappings
	// the highest role wins.
	Role string `json:"role,omitempty"`
	// Grant, when set, gives members access to a machine or to every
	// machine carrying a set of tags.
	Grant *IdPGrant `json:"grant,omitempty"`
	// AccessRoleID, when set, assigns members that access role.
	AccessRoleID string    `json:"access_role_id,omitempty"`
	CreatedBy    string    `json:"created_by,omitempty"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
}

// IdPGrant is the machine access an IdP group mapping gives.
type IdPGrant struct {
	// MachineID names one machine. Exactly one of MachineID and MachineTags
	// is set.
	MachineID string `json:"machine_id,omitempty"`
	// MachineTags selects every machine carrying all of these tags,
	// including machines added after the mapping.
	MachineTags map[string]string `json:"machine_tags,omitempty"`
	AccessType  string            `json:"access_type"`
	RemoteUsers []string          `json:"remote_users,omitempty"`
}

// Matches reports whether the grant applies to machine m.
func (g *IdPGrant) Matches(m *Machine) bool {
	if g.MachineID != "" {
		return g.MachineID == m.ID
	}
	if len(g.MachineTags) == 0 {
		return false
	}
	for k, v := range g.MachineTags {
		if got, ok := m.Tags[k]; !ok || got != v {
			return false
		}
	}
	return true
}

// Normalize trims what an admin typed.
func (m *IdPGroupMapping) Normalize() {
	m.Group = strings.TrimSpace(m.Group)
	m.Role = strings.TrimSpace(m.Role)
	m.AccessRoleID = strings.TrimSpace(m.AccessRoleID)
	if m.Grant != nil {
		m.Grant.MachineID = strings.TrimSpace(m.Grant.MachineID)
		m.Grant.AccessType = strings.TrimSpace(m.Grant.AccessType)
		users := m.Grant.RemoteUsers[:0]
		for _, u := range m.Grant.RemoteUsers {
			if u = strings.TrimSpace(u); u != "" && !slices.Contains(users, u) {
				users = append(users, u)
			}
		}
		m.Grant.RemoteUsers = users
	}
}

// Validate checks m. validateTargets applies the server's rules for an
// access type and its remote users; nil skips them.
func (m *IdPGroupMapping) Validate(validateTargets func(accessType string, remoteUsers []string) error) error {
	m.Normalize()
	if m.Group == "" {
		return errors.New("group is required")
	}
	if len(m.Group) > MaxIdPGroupLength {
		return fmt.Errorf("group is longer than %d characters", MaxIdPGroupLength)
	}
	if strings.IndexFunc(m.Group, unicode.IsControl) >= 0 {
		return errors.New("group contains control characters")
	}
	switch m.Role {
	case "", RoleUser, RoleAuditor, RoleOperator, RoleAdmin:
	default:
		return fmt.Errorf("unknown role %q (want admin, operator, auditor or user)", m.Role)
	}
	if m.Role == "" && m.Grant == nil && m.AccessRoleID == "" {
		return errors.New("set a role, a grant, an access role, or several")
	}
	if m.Grant != nil {
		t := CapabilityTarget{
			MachineID:   m.Grant.MachineID,
			MachineTags: m.Grant.MachineTags,
			AccessType:  m.Grant.AccessType,
			RemoteUsers: m.Grant.RemoteUsers,
		}
		if err := t.validate(validateTargets); err != nil {
			return fmt.Errorf("grant: %w", err)
		}
	}
	return nil
}

// RoleRank orders roles by privilege; an unknown role ranks 0.
func RoleRank(role string) int {
	switch role {
	case RoleUser:
		return 1
	case RoleAuditor:
		return 2
	case RoleOperator:
		return 3
	case RoleAdmin:
		return 4
	}
	return 0
}

// IdPGroupsFromClaim reads a groups claim: a list of strings or a single
// string. Blank and duplicate entries are dropped and the result is capped
// at MaxIdPGroups.
func IdPGroupsFromClaim(raw any) []string {
	var in []string
	switch v := raw.(type) {
	case string:
		in = []string{v}
	case []any:
		for _, e := range v {
			if s, ok := e.(string); ok {
				in = append(in, s)
			}
		}
	case []string:
		in = v
	}
	out := make([]string, 0, len(in))
	for _, g := range in {
		g = strings.TrimSpace(g)
		if g == "" || len(g) > MaxIdPGroupLength || slices.Contains(out, g) {
			continue
		}
		out = append(out, g)
		if len(out) == MaxIdPGroups {
			break
		}
	}
	slices.Sort(out)
	return out
}

// IdPMappedGrant links a grant to a mapping that justifies it. A grant stays
// while at least one link remains.
type IdPMappedGrant struct {
	PermissionID string   `json:"permission_id"`
	MappingID    string   `json:"mapping_id"`
	UserID       string   `json:"user_id"`
	MachineID    string   `json:"machine_id"`
	AccessType   string   `json:"access_type"`
	RemoteUsers  []string `json:"remote_users"`
}

// IdPUserSync is what the last sign-in through the provider said about a
// user. Mapping changes are applied to every synced user from these groups.
// IdPRefreshToken is the sealed provider refresh token kept for a user who
// signed in with polling on, so their groups can be read again between
// sign-ins. Version changes on every write; the poll only replaces or
// deletes the version it read.
type IdPRefreshToken struct {
	UserID   string
	Issuer   string
	Subject  string
	Sealed   []byte
	Version  int64
	PolledAt *time.Time
}

type IdPUserSync struct {
	UserID string   `json:"user_id"`
	Groups []string `json:"groups"`
	// MappedRole is the role the last sync gave the user, or "" when no
	// mapping set one. A role an admin set by hand since then is left alone.
	MappedRole string    `json:"mapped_role,omitempty"`
	SyncedAt   time.Time `json:"synced_at"`
}
