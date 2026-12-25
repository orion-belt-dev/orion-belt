package sdk

import (
	"time"

	"github.com/orion-belt-dev/orion-belt/pkg/common"
	"github.com/orion-belt-dev/orion-belt/pkg/notify"
)

// User is a platform user account.
type User = common.User

// Machine is a target machine visible via the API.
type Machine = common.Machine

// AccessRequest is a temporary access request record.
type AccessRequest = common.AccessRequest

// Session is an SSH/web terminal session.
type Session = common.Session

// AuditLog is an audit log entry.
type AuditLog = common.AuditLog

// Notification is an in-app notification.
type Notification = common.Notification

// NotificationPrefs controls per-user notification channel behavior.
type NotificationPrefs = common.NotificationPrefs

// NotificationPolicy is the admin-set boundary that per-user preferences are
// resolved within.
type NotificationPolicy = common.NotificationPolicy

// NotificationTemplate is the admin-editable copy for one notification event.
type NotificationTemplate = notify.Template

// NotificationTemplateEntry is one event's copy as the admin endpoint reports
// it: the effective template, plus what the built-in default says and which
// placeholders the event supports, so a caller can edit without guessing.
type NotificationTemplateEntry struct {
	NotificationTemplate

	// Customized reports that this event's copy is a stored override rather
	// than the built-in default — the only case where a reset does anything.
	Customized   bool     `json:"customized"`
	DefaultTitle string   `json:"default_title"`
	DefaultBody  string   `json:"default_body"`
	Placeholders []string `json:"placeholders"`
}

// GatewayInfo is the set of addresses the gateway advertises to clients and
// agents. These are the reachable addresses to hand out, not bind addresses.
type GatewayInfo struct {
	PublicURL     string `json:"public_url"`
	UIURL         string `json:"ui_url"`
	SSHHost       string `json:"ssh_host"`
	SSHPort       int    `json:"ssh_port"`
	APIPort       int    `json:"api_port"`
	PublicSSHHost string `json:"public_ssh_host,omitempty"`
	PublicSSHPort int    `json:"public_ssh_port,omitempty"`
}

// NotificationPolicyResult is the stored policy together with the channels and
// event types this server build implements, which is what a caller needs to
// submit a policy the server will accept.
type NotificationPolicyResult struct {
	Policy NotificationPolicy `json:"policy"`

	// KnownChannels lists every delivery channel this build implements.
	KnownChannels []string `json:"known_channels"`

	// KnownEvents lists every notification event type that can be made
	// mandatory.
	KnownEvents []string `json:"known_events"`
}

// NotificationPrefsResult is a user's preferences together with the admin
// bounds the server applied to them.
type NotificationPrefsResult struct {
	NotificationPrefs

	// AllowedChannels lists the channels this user may enable.
	AllowedChannels []string `json:"allowed_channels"`

	// KnownEvents lists every event type EventTypes can name.
	KnownEvents []string `json:"known_events,omitempty"`

	// MandatoryEvents maps a channel to the event types delivered on it
	// regardless of preference. These cannot be switched off.
	MandatoryEvents map[string][]string `json:"mandatory_events,omitempty"`

	// Adjusted reports that the submitted preferences were corrected to fit
	// the policy, so the stored result differs from what was sent.
	Adjusted bool `json:"adjusted,omitempty"`
}

// APIKey is a persisted API key record (masked form).
type APIKey = common.APIKey

// Permission is a machine access permission record.
type Permission = common.Permission

// AccessExplanation is an access decision and the relationships behind it.
type AccessExplanation = common.AccessExplanation

// AccessLink is one relationship considered for an access decision.
type AccessLink = common.AccessLink

// AnomalySettings are the anomaly detector's thresholds.
type AnomalySettings = common.AnomalySettings

// AnomalyPreview compares the flags of the settings in force with proposed
// ones over recent sessions.
type AnomalyPreview = common.AnomalyPreview

// RiskPolicy routes access requests by risk: auto-approve or escalate.
type RiskPolicy = common.RiskPolicy

// TicketPolicy decides whether access requests must name a change ticket.
type TicketPolicy = common.TicketPolicy

// OIDCInfo says whether the console offers single sign-on.
type OIDCInfo struct {
	Enabled     bool   `json:"enabled"`
	DisplayName string `json:"display_name,omitempty"`
	LoginURL    string `json:"login_url,omitempty"`
}

// CapabilityDefinition is an admin-defined, named capability in its current
// version.
type CapabilityDefinition = common.CapabilityDefinition

// CapabilityVersion is one stored version of a capability definition.
type CapabilityVersion = common.CapabilityVersion

// CapabilityTarget is one machine selection within a capability definition.
type CapabilityTarget = common.CapabilityTarget

// CapabilityDefinitionInput creates or replaces a capability definition.
// Version is the version an update is based on; leave it zero on create.
type CapabilityDefinitionInput struct {
	Name          string             `json:"name"`
	Description   string             `json:"description,omitempty"`
	Targets       []CapabilityTarget `json:"targets"`
	Relationships []string           `json:"relationships,omitempty"`
	Version       int                `json:"version,omitempty"`
}

// IdPGroupMapping turns membership of an identity-provider group into a
// role, a machine grant, or both.
type IdPGroupMapping = common.IdPGroupMapping

// IdPGrant is the machine access an IdP group mapping gives.
type IdPGrant = common.IdPGrant

// IdPGroupMappingInput creates or replaces an IdP group mapping. Set Role,
// Grant, or both.
type IdPGroupMappingInput struct {
	Group string    `json:"group"`
	Role  string    `json:"role,omitempty"`
	Grant *IdPGrant `json:"grant,omitempty"`
	// AccessRoleID assigns members an access role.
	AccessRoleID string `json:"access_role_id,omitempty"`
}

// AccessRole is a named bundle of machine grants assigned to users.
type AccessRole = common.AccessRole

// AccessRoleMember is one assignment of an access role to a user.
type AccessRoleMember = common.AccessRoleMember

// AccessRoleInput creates or replaces an access role.
type AccessRoleInput struct {
	Name        string     `json:"name"`
	Description string     `json:"description,omitempty"`
	Grants      []IdPGrant `json:"grants"`
}

// CommandRule allows or denies commands on a machine or on machines with
// given tags.
type CommandRule = common.CommandRule

// CommandRuleInput creates or replaces a command rule. Set exactly one of
// MachineID and MachineTags, and at least one allow or deny pattern.
type CommandRuleInput struct {
	Name        string            `json:"name"`
	MachineID   string            `json:"machine_id,omitempty"`
	MachineTags map[string]string `json:"machine_tags,omitempty"`
	Allow       []string          `json:"allow,omitempty"`
	Deny        []string          `json:"deny,omitempty"`
}

// CommandCheck is what the command rules would decide for one command.
type CommandCheck struct {
	Allowed bool     `json:"allowed"`
	Reason  string   `json:"reason,omitempty"`
	RuleIDs []string `json:"rule_ids,omitempty"`
}

// RiskDecision is how the risk policy routed one request.
type RiskDecision = common.RiskDecision

// AccessAnomaly is a session flagged as unusual (not blocked).
type AccessAnomaly = common.AccessAnomaly

// SSHKey is a user SSH key record.
type SSHKey = common.SSHKey

// SSHCertificate is a lifecycle record for an issued SSH certificate.
type SSHCertificate = common.SSHCertificate

// CreateAccessRequestRequest is the payload for creating a JIT access request.
type CreateAccessRequestRequest struct {
	MachineID   string   `json:"machine_id"`
	Reason      string   `json:"reason"`
	Duration    int      `json:"duration"`
	AccessType  string   `json:"access_type,omitempty"`
	RemoteUsers []string `json:"remote_users,omitempty"`
	// TicketRef names the change ticket; the ticket policy may require it.
	TicketRef string `json:"ticket_ref,omitempty"`
}

// TrustedCA is the SSH CA public-key material for client trust setup.
type TrustedCA struct {
	Enabled bool   `json:"enabled"`
	UserCA  string `json:"user_ca"`
	HostCA  string `json:"host_ca"`
}

// IssuedCert is the response from requesting a short-lived SSH user cert.
type IssuedCert struct {
	Certificate string    `json:"certificate"`
	Serial      string    `json:"serial"`
	ExpiresAt   time.Time `json:"expires_at"`
}

// BootstrapCode is a short-lived browser bootstrap code.
type BootstrapCode struct {
	Code      string    `json:"code"`
	ExpiresAt time.Time `json:"expires_at"`
}

// LoginUser is the nested user payload included in login responses.
type LoginUser struct {
	ID              string `json:"id"`
	Username        string `json:"username"`
	Email           string `json:"email"`
	IsAdmin         bool   `json:"is_admin"`
	Role            string `json:"role,omitempty"`
	MFAEnabled      bool   `json:"mfa_enabled,omitempty"`
	PasswordSet     bool   `json:"password_set,omitempty"`
	MustSetPassword bool   `json:"must_set_password,omitempty"`
}

// PasswordLoginResult is the response from password login.
type PasswordLoginResult struct {
	SessionToken string    `json:"session_token"`
	AccessToken  string    `json:"access_token"`
	ExpiresAt    time.Time `json:"expires_at"`
	User         LoginUser `json:"user"`
}

// APIKeyLoginResult is the response from SSH key challenge login.
type APIKeyLoginResult struct {
	APIKey    string    `json:"api_key"`
	ExpiresAt time.Time `json:"expires_at"`
	User      LoginUser `json:"user"`
}

// JWTLoginResult is the response from JWT challenge login.
type JWTLoginResult struct {
	AccessToken string    `json:"access_token"`
	TokenType   string    `json:"token_type"`
	ExpiresAt   time.Time `json:"expires_at"`
	User        LoginUser `json:"user"`
}

// AuthUser describes the current authenticated user payload from /auth/me.
type AuthUser struct {
	ID              string    `json:"id"`
	Username        string    `json:"username"`
	Email           string    `json:"email"`
	PublicKey       string    `json:"public_key"`
	IsAdmin         bool      `json:"is_admin"`
	Role            string    `json:"role"`
	MFAEnabled      bool      `json:"mfa_enabled"`
	WebAuthnEnabled bool      `json:"webauthn_enabled"`
	PasswordSet     bool      `json:"password_set"`
	MustSetPassword bool      `json:"must_set_password"`
	CreatedAt       time.Time `json:"created_at"`
	UpdatedAt       time.Time `json:"updated_at"`
}

// CreateAPIKeyRequest creates a user-owned API key.
type CreateAPIKeyRequest struct {
	Name string `json:"name"`

	// ExpiresIn is the key's lifetime in DAYS, not seconds. Nil means the key
	// never expires.
	ExpiresIn *int `json:"expires_in,omitempty"`
}

// CreateAPIKeyResponse includes the one-time raw API key material.
type CreateAPIKeyResponse struct {
	ID        string     `json:"id"`
	Name      string     `json:"name"`
	APIKey    string     `json:"api_key"`
	KeyPrefix string     `json:"key_prefix"`
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
	CreatedAt time.Time  `json:"created_at"`
}

// SetupStatus is the first-run operator checklist response.
type SetupStatus struct {
	Complete bool `json:"complete"`
	Steps    struct {
		AdminExists        bool `json:"admin_exists"`
		HasMachines        bool `json:"has_machines"`
		HasConnectedAgents bool `json:"has_connected_agents"`
		HasUsers           bool `json:"has_users"`
		HasPermissions     bool `json:"has_permissions"`
	} `json:"steps"`
	Counts struct {
		Admins          int `json:"admins"`
		Users           int `json:"users"`
		Machines        int `json:"machines"`
		ConnectedAgents int `json:"connected_agents"`
		Permissions     int `json:"permissions"`
	} `json:"counts"`
	Next string `json:"next"`
}

// UsageDashboard is the operator usage analytics response.
type UsageDashboard struct {
	WindowHours  int       `json:"window_hours"`
	From         time.Time `json:"from"`
	To           time.Time `json:"to"`
	GeneratedAt  time.Time `json:"generated_at"`
	AccessVolume struct {
		SessionsTotal    int `json:"sessions_total"`
		SessionsActive   int `json:"sessions_active"`
		RequestsTotal    int `json:"requests_total"`
		RequestsPending  int `json:"requests_pending"`
		RequestsApproved int `json:"requests_approved"`
		RequestsRejected int `json:"requests_rejected"`
	} `json:"access_volume"`
	ApprovalLatency struct {
		SampleSize     int     `json:"sample_size"`
		AverageSeconds float64 `json:"average_seconds"`
		P50Seconds     float64 `json:"p50_seconds"`
		P95Seconds     float64 `json:"p95_seconds"`
	} `json:"approval_latency"`
	TopTargets []struct {
		MachineID    string `json:"machine_id"`
		MachineName  string `json:"machine_name"`
		SessionCount int    `json:"session_count"`
	} `json:"top_targets"`
}

// PluginConfigField describes a plugin config schema field.
type PluginConfigField struct {
	Key         string              `json:"key"`
	Label       string              `json:"label"`
	Type        string              `json:"type"`
	Secret      bool                `json:"secret,omitempty"`
	Destination bool                `json:"destination,omitempty"`
	Required    bool                `json:"required,omitempty"`
	Placeholder string              `json:"placeholder,omitempty"`
	Help        string              `json:"help,omitempty"`
	Fields      []PluginConfigField `json:"fields,omitempty"`
}

// PluginInfo is the plugin status payload returned by admin plugin endpoints.
type PluginInfo struct {
	Name       string                 `json:"name"`
	Version    string                 `json:"version"`
	Enabled    bool                   `json:"enabled"`
	Configured bool                   `json:"configured"`
	LastError  string                 `json:"last_error,omitempty"`
	Config     map[string]interface{} `json:"config,omitempty"`
	HasWebhook bool                   `json:"has_webhook"`
	Schema     []PluginConfigField    `json:"schema,omitempty"`
}

// AgentInstallScriptRequest requests a one-shot agent install script.
type AgentInstallScriptRequest struct {
	Name     string            `json:"name"`
	Hostname string            `json:"hostname,omitempty"`
	Port     int               `json:"port,omitempty"`
	Tags     map[string]string `json:"tags,omitempty"`
	// Target is "host" (default: a shell script) or "kubernetes" (a manifest
	// for kubectl apply). OS and PackageBaseURL apply to hosts only.
	Target         string `json:"target,omitempty"`
	OS             string `json:"os,omitempty"`
	GatewayHost    string `json:"gateway_host"`
	GatewayPort    int    `json:"gateway_port,omitempty"`
	PackageBaseURL string `json:"package_base_url,omitempty"`
	Version        string `json:"version,omitempty"`
	// AllowUnsignedBuild accepts packages the release key did not sign, for a
	// local snapshot build. The server audits it.
	AllowUnsignedBuild bool `json:"allow_unsigned_build,omitempty"`
	// Tunnels sets where a host agent relays "rdp" and "vnc": "host:port", or
	// "off" to refuse the protocol. Unset protocols keep the agent default.
	Tunnels map[string]string `json:"tunnels,omitempty"`
}

// RegisterAgentRequest is the public payload for direct agent registration.
type RegisterAgentRequest struct {
	Name      string            `json:"name"`
	Hostname  string            `json:"hostname"`
	Port      int               `json:"port"`
	PublicKey string            `json:"public_key"`
	Tags      map[string]string `json:"tags,omitempty"`
}

// RegisterAgentResponse is returned after direct agent registration.
type RegisterAgentResponse struct {
	UserID          string `json:"user_id,omitempty"`
	MachineID       string `json:"machine_id"`
	Message         string `json:"message"`
	HostCertificate string `json:"host_certificate,omitempty"`
	HostCAPublicKey string `json:"host_ca_public_key,omitempty"`
}

// RegisterClientRequest is the public payload for user registration.
type RegisterClientRequest struct {
	Username  string `json:"username"`
	Email     string `json:"email"`
	PublicKey string `json:"public_key"`
	IsAdmin   bool   `json:"is_admin,omitempty"`
}

// RegisterClientResponse is returned after client registration.
type RegisterClientResponse struct {
	UserID  string `json:"user_id"`
	Message string `json:"message"`
}

// AgentInstallScriptResponse returns generated install script content.
type AgentInstallScriptResponse struct {
	// Target is "host" or "kubernetes".
	Target string `json:"target,omitempty"`
	// Script is set for a host, Manifest for a Kubernetes cluster. Both
	// contain the agent's private key.
	Script    string `json:"script,omitempty"`
	Manifest  string `json:"manifest,omitempty"`
	MachineID string `json:"machine_id"`
	UserID    string `json:"user_id"`
	AgentName string `json:"agent_name"`
	PublicKey string `json:"public_key"`
	Filename  string `json:"filename"`
	Message   string `json:"message"`
	// UnsignedBuild reports that the script may install unsigned packages.
	UnsignedBuild bool `json:"unsigned_build,omitempty"`
}

// MFAEnrollResponse returns the enrollment challenge material.
type MFAEnrollResponse struct {
	Secret      string   `json:"secret"`
	OTPAuthURL  string   `json:"otpauth_url"`
	BackupCodes []string `json:"backup_codes"`
	Message     string   `json:"message"`
}

// MFAStatus returns MFA state for the current user.
type MFAStatus struct {
	MFAEnabled  bool `json:"mfa_enabled"`
	MFARequired bool `json:"mfa_required"`
}

// WebAuthnCredentialInfo is the credential list payload shown in UI.
type WebAuthnCredentialInfo struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	CreatedAt time.Time `json:"created_at"`
	CredID    string    `json:"cred_id"`
}

// CreateUserRequest is the admin payload for creating users.
type CreateUserRequest struct {
	Username  string `json:"username"`
	Email     string `json:"email"`
	PublicKey string `json:"public_key,omitempty"`
	Role      string `json:"role,omitempty"`
	IsAdmin   bool   `json:"is_admin,omitempty"`
}

// UpdateUserRequest is the admin payload for updating users.
type UpdateUserRequest struct {
	Email     *string `json:"email,omitempty"`
	PublicKey *string `json:"public_key,omitempty"`
	IsAdmin   *bool   `json:"is_admin,omitempty"`
	Role      *string `json:"role,omitempty"`
}

// CreateMachineRequest is the admin payload for creating machines.
type CreateMachineRequest struct {
	Name     string            `json:"name"`
	Hostname string            `json:"hostname"`
	Port     int               `json:"port,omitempty"`
	Tags     map[string]string `json:"tags,omitempty"`
	AgentID  string            `json:"agent_id,omitempty"`
	IsActive *bool             `json:"is_active,omitempty"`
}

// UpdateMachineRequest is the admin payload for updating machines.
type UpdateMachineRequest struct {
	Name     *string            `json:"name,omitempty"`
	Hostname *string            `json:"hostname,omitempty"`
	Port     *int               `json:"port,omitempty"`
	Tags     *map[string]string `json:"tags,omitempty"`
	AgentID  *string            `json:"agent_id,omitempty"`
	// IsActive pauses (false) or resumes (true); AdminState can say more.
	IsActive *bool `json:"is_active,omitempty"`
	// AdminState is active, paused, revoked or archived.
	AdminState *string `json:"admin_state,omitempty"`
}

// GrantPermissionRequest is the admin payload for new permissions.
type GrantPermissionRequest struct {
	UserID      string   `json:"user_id"`
	MachineID   string   `json:"machine_id"`
	AccessType  string   `json:"access_type"`
	RemoteUsers []string `json:"remote_users,omitempty"`
	ExpiresAt   string   `json:"expires_at,omitempty"`
	DurationSec *int     `json:"duration_seconds,omitempty"`
}

// UpdatePermissionRequest is the admin payload for updating permissions.
type UpdatePermissionRequest struct {
	AccessType  *string  `json:"access_type,omitempty"`
	RemoteUsers []string `json:"remote_users,omitempty"`
	ExpiresAt   *string  `json:"expires_at,omitempty"`
	DurationSec *int     `json:"duration_seconds,omitempty"`
}

// FileEntry describes one path entry in file-browser listings.
type FileEntry struct {
	Name    string `json:"name"`
	Path    string `json:"path"`
	IsDir   bool   `json:"is_dir"`
	Size    int64  `json:"size"`
	MTime   int64  `json:"mtime"`
	IsError bool   `json:"-"`
}

// FileListResponse is returned from /files/list.
type FileListResponse struct {
	Path    string      `json:"path"`
	Entries []FileEntry `json:"entries,omitempty"`
	Raw     string      `json:"raw,omitempty"`
}

// FileUploadResponse is returned from /files/upload.
type FileUploadResponse struct {
	Message string `json:"message"`
	Path    string `json:"path"`
	Size    int    `json:"size"`
}

// Capability is one thing a user could ask for (a remote login on a machine
// with a given access type), why it is offered, and whether it is already
// held.
type Capability struct {
	ID            string            `json:"id"`
	MachineID     string            `json:"machine_id"`
	MachineName   string            `json:"machine_name"`
	Hostname      string            `json:"hostname,omitempty"`
	Port          int               `json:"port,omitempty"`
	MachineActive bool              `json:"machine_active"`
	Tags          map[string]string `json:"tags,omitempty"`
	// RemoteUser is the login on the target machine. Empty means any login
	// the approver allows.
	RemoteUser   string     `json:"remote_user"`
	AccessType   string     `json:"access_type"`
	Status       string     `json:"status"`
	Source       string     `json:"source"`
	Reason       string     `json:"reason"`
	PermissionID string     `json:"permission_id,omitempty"`
	RequestID    string     `json:"request_id,omitempty"`
	ExpiresAt    *time.Time `json:"expires_at,omitempty"`
	LastUsedAt   *time.Time `json:"last_used_at,omitempty"`
}

// CapabilityCatalog is the response of GET /capabilities.
type CapabilityCatalog struct {
	UserID       string       `json:"user_id"`
	Scope        string       `json:"scope"`
	GeneratedAt  string       `json:"generated_at"`
	Truncated    bool         `json:"truncated"`
	Capabilities []Capability `json:"capabilities"`
}
