package common

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
)

// Bounds on a capability definition, so a definition stays something a
// person can read in one screen and the API cannot be used to store blobs.
const (
	MaxCapabilityNameLength        = 128
	MaxCapabilityDescriptionLength = 2000
	MaxCapabilityTargets           = 50
	MaxCapabilityCommands          = 50
	MaxCapabilityCommandLength     = 512
	MaxCapabilityRemoteUsers       = 20
	MaxCapabilityTagSelectors      = 10
)

// Relationships a capability can be offered through: how a user is tied to
// one of its target machines. They match the capability catalog's sources.
const (
	CapabilityRelGrant     = "grant"
	CapabilityRelRequest   = "request"
	CapabilityRelSession   = "session"
	CapabilityRelTag       = "tag"
	CapabilityRelDirectory = "directory"
)

var capabilityRelationships = []string{
	CapabilityRelGrant, CapabilityRelRequest, CapabilityRelSession, CapabilityRelTag, CapabilityRelDirectory,
}

// CapabilityDefinition is an admin-defined, named capability such as
// "restart payment service": a mapping from a name people understand to the
// machines, logins and commands it stands for.
//
// Every edit stores a new immutable version, and archiving replaces deletion,
// so anything that recorded a (definition, version) pair can still resolve
// exactly what it referred to.
type CapabilityDefinition struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	CapabilitySpec
	// Version is the current version; it starts at 1 and grows by one per edit.
	Version    int        `json:"version"`
	ArchivedAt *time.Time `json:"archived_at,omitempty"`
	CreatedAt  time.Time  `json:"created_at"`
	CreatedBy  string     `json:"created_by,omitempty"`
	UpdatedAt  time.Time  `json:"updated_at"`
	UpdatedBy  string     `json:"updated_by,omitempty"`
}

// CapabilitySpec is the part of a definition that changes from version to
// version along with its name and description.
type CapabilitySpec struct {
	Targets []CapabilityTarget `json:"targets"`
	// Relationships limits who the capability is offered to: users related to
	// a target machine in one of these ways. Empty offers it to everyone.
	Relationships []string `json:"relationships,omitempty"`
}

// CapabilityTarget is one machine selection plus what the capability allows
// on it.
type CapabilityTarget struct {
	// MachineID names one machine. Exactly one of MachineID and MachineTags
	// is set.
	MachineID string `json:"machine_id,omitempty"`
	// MachineTags selects every machine carrying all of these tags.
	MachineTags map[string]string `json:"machine_tags,omitempty"`
	AccessType  string            `json:"access_type"`
	// RemoteUsers are the logins (or, for k8s, namespace/role scopes) the
	// capability needs. Empty for rdp and vnc.
	RemoteUsers []string `json:"remote_users,omitempty"`
	// Commands documents what the capability is for. They are recorded with
	// each version but not enforced: a session opened under the capability
	// is not limited to them.
	Commands []string `json:"commands,omitempty"`
}

// CapabilityVersion is one stored version of a definition.
type CapabilityVersion struct {
	DefinitionID string `json:"definition_id"`
	Version      int    `json:"version"`
	Name         string `json:"name"`
	Description  string `json:"description,omitempty"`
	CapabilitySpec
	CreatedAt time.Time `json:"created_at"`
	CreatedBy string    `json:"created_by,omitempty"`
}

var tagKeyRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.:/-]{0,62}$`)

// Normalize trims the definition's text fields, drops empty and duplicate
// list entries, and sorts relationships, so equal definitions compare equal.
func (d *CapabilityDefinition) Normalize() {
	d.Name = strings.Join(strings.Fields(d.Name), " ")
	d.Description = strings.TrimSpace(d.Description)
	d.CapabilitySpec.normalize()
}

func (s *CapabilitySpec) normalize() {
	if s.Targets == nil {
		s.Targets = []CapabilityTarget{}
	}
	for i := range s.Targets {
		t := &s.Targets[i]
		t.MachineID = strings.TrimSpace(t.MachineID)
		t.AccessType = strings.ToLower(strings.TrimSpace(t.AccessType))
		t.RemoteUsers = cleanList(t.RemoteUsers)
		t.Commands = cleanList(t.Commands)
		if len(t.MachineTags) > 0 {
			tags := make(map[string]string, len(t.MachineTags))
			for k, v := range t.MachineTags {
				tags[strings.TrimSpace(k)] = strings.TrimSpace(v)
			}
			t.MachineTags = tags
		} else {
			t.MachineTags = nil
		}
	}
	rels := cleanList(s.Relationships)
	for i := range rels {
		rels[i] = strings.ToLower(rels[i])
	}
	slices.Sort(rels)
	s.Relationships = slices.Compact(rels)
}

func cleanList(in []string) []string {
	out := make([]string, 0, len(in))
	for _, v := range in {
		v = strings.TrimSpace(v)
		if v != "" && !slices.Contains(out, v) {
			out = append(out, v)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// Validate normalizes the definition and reports the first problem with it.
// validateTargets checks remote users against an access type the way grants
// are checked; pass nil to skip that check.
func (d *CapabilityDefinition) Validate(validateTargets func(accessType string, remoteUsers []string) error) error {
	d.Normalize()
	if d.Name == "" {
		return errors.New("name is required")
	}
	if len(d.Name) > MaxCapabilityNameLength {
		return fmt.Errorf("name is longer than %d characters", MaxCapabilityNameLength)
	}
	if strings.IndexFunc(d.Name, unicode.IsControl) >= 0 {
		return errors.New("name contains control characters")
	}
	if len(d.Description) > MaxCapabilityDescriptionLength {
		return fmt.Errorf("description is longer than %d characters", MaxCapabilityDescriptionLength)
	}
	if len(d.Targets) == 0 {
		return errors.New("at least one target is required")
	}
	if len(d.Targets) > MaxCapabilityTargets {
		return fmt.Errorf("at most %d targets are allowed", MaxCapabilityTargets)
	}
	for i := range d.Targets {
		if err := d.Targets[i].validate(validateTargets); err != nil {
			return fmt.Errorf("targets[%d]: %w", i, err)
		}
	}
	for _, r := range d.Relationships {
		if !slices.Contains(capabilityRelationships, r) {
			return fmt.Errorf("unknown relationship %q (want one of %s)", r, strings.Join(capabilityRelationships, ", "))
		}
	}
	return nil
}

func (t *CapabilityTarget) validate(validateTargets func(string, []string) error) error {
	switch {
	case t.MachineID == "" && len(t.MachineTags) == 0:
		return errors.New("machine_id or machine_tags is required")
	case t.MachineID != "" && len(t.MachineTags) > 0:
		return errors.New("set machine_id or machine_tags, not both")
	case len(t.MachineTags) > MaxCapabilityTagSelectors:
		return fmt.Errorf("at most %d machine_tags are allowed", MaxCapabilityTagSelectors)
	}
	for k, v := range t.MachineTags {
		if !tagKeyRe.MatchString(k) {
			return fmt.Errorf("invalid tag key %q", k)
		}
		if len(v) > 256 {
			return fmt.Errorf("tag %q value is longer than 256 characters", k)
		}
	}
	switch t.AccessType {
	case AccessTypeSSH, AccessTypeSCP, AccessTypeBoth, AccessTypeRDP, AccessTypeVNC, AccessTypeK8s:
	case "":
		return errors.New("access_type is required")
	default:
		return fmt.Errorf("unknown access_type %q", t.AccessType)
	}
	if IsTunnelAccessType(t.AccessType) && len(t.RemoteUsers) > 0 {
		return fmt.Errorf("remote_users must be empty for %s", t.AccessType)
	}
	if len(t.RemoteUsers) > MaxCapabilityRemoteUsers {
		return fmt.Errorf("at most %d remote_users are allowed", MaxCapabilityRemoteUsers)
	}
	for _, u := range t.RemoteUsers {
		if len(u) > 128 || strings.IndexFunc(u, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) >= 0 {
			return fmt.Errorf("invalid remote user %q", u)
		}
	}
	if validateTargets != nil {
		if err := validateTargets(t.AccessType, t.RemoteUsers); err != nil {
			return err
		}
	}
	if len(t.Commands) > MaxCapabilityCommands {
		return fmt.Errorf("at most %d commands are allowed", MaxCapabilityCommands)
	}
	for _, c := range t.Commands {
		if len(c) > MaxCapabilityCommandLength {
			return fmt.Errorf("a command is longer than %d characters", MaxCapabilityCommandLength)
		}
		if strings.ContainsFunc(c, func(r rune) bool { return r != '\t' && unicode.IsControl(r) }) {
			return errors.New("a command contains control characters")
		}
	}
	return nil
}
