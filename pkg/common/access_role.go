package common

import (
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"
)

// Limits on access roles.
const (
	MaxAccessRoleName        = 100
	MaxAccessRoleDescription = 500
	MaxAccessRoleGrants      = 50
)

// Where an access role assignment came from.
const (
	AccessRoleSourceDirect = "direct" // assigned by an admin
	AccessRoleSourceIdP    = "idp"    // given by an IdP group mapping
)

// AccessRole is a named bundle of machine grants. Assigning it to a user
// creates those grants as ordinary permissions, linked to the role, so the
// ReBAC check is unchanged; unassigning it or editing it revokes or adjusts
// them. Grants made by hand are never taken over or removed.
type AccessRole struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	// Grants have the same shape as an IdP group mapping's grant: one
	// machine, or every machine carrying a set of tags, including machines
	// added later.
	Grants    []IdPGrant          `json:"grants"`
	Members   []*AccessRoleMember `json:"members,omitempty"`
	CreatedBy string              `json:"created_by,omitempty"`
	CreatedAt time.Time           `json:"created_at"`
	UpdatedAt time.Time           `json:"updated_at"`
}

// AccessRoleMember is one assignment of a role to a user. A user can hold
// the same role both directly and through an IdP group; each is its own
// assignment.
type AccessRoleMember struct {
	RoleID     string    `json:"role_id"`
	UserID     string    `json:"user_id"`
	Source     string    `json:"source"`
	AssignedBy string    `json:"assigned_by,omitempty"`
	AssignedAt time.Time `json:"assigned_at"`
}

// AccessRoleGrant links a permission to a role that justifies it.
type AccessRoleGrant struct {
	PermissionID string   `json:"permission_id"`
	RoleID       string   `json:"role_id"`
	UserID       string   `json:"user_id"`
	MachineID    string   `json:"machine_id"`
	AccessType   string   `json:"access_type"`
	RemoteUsers  []string `json:"remote_users"`
}

// Normalize trims what an admin typed.
func (r *AccessRole) Normalize() {
	r.Name = strings.TrimSpace(r.Name)
	r.Description = strings.TrimSpace(r.Description)
	for i := range r.Grants {
		g := &r.Grants[i]
		g.MachineID = strings.TrimSpace(g.MachineID)
		g.AccessType = strings.TrimSpace(g.AccessType)
		g.RemoteUsers = cleanList(g.RemoteUsers)
		if len(g.MachineTags) == 0 {
			g.MachineTags = nil
		}
	}
	if r.Grants == nil {
		r.Grants = []IdPGrant{}
	}
}

// Validate rejects a role that cannot be applied. validateTargets checks the
// remote users or scopes of each grant for its access type.
func (r *AccessRole) Validate(validateTargets func(accessType string, remoteUsers []string) error) error {
	r.Normalize()
	if r.Name == "" || len(r.Name) > MaxAccessRoleName {
		return fmt.Errorf("name is required (at most %d characters)", MaxAccessRoleName)
	}
	if strings.IndexFunc(r.Name, unicode.IsControl) >= 0 {
		return errors.New("name contains control characters")
	}
	if len(r.Description) > MaxAccessRoleDescription {
		return fmt.Errorf("description is longer than %d characters", MaxAccessRoleDescription)
	}
	if len(r.Grants) == 0 {
		return errors.New("a role needs at least one grant")
	}
	if len(r.Grants) > MaxAccessRoleGrants {
		return fmt.Errorf("at most %d grants per role", MaxAccessRoleGrants)
	}
	for i, g := range r.Grants {
		t := CapabilityTarget{MachineID: g.MachineID, MachineTags: g.MachineTags, AccessType: g.AccessType, RemoteUsers: g.RemoteUsers}
		if err := t.validate(validateTargets); err != nil {
			return fmt.Errorf("grant %d: %w", i+1, err)
		}
	}
	return nil
}
