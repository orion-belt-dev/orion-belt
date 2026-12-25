package database

import (
	"context"
	"time"

	"github.com/orion-belt-dev/orion-belt/pkg/common"
	"github.com/orion-belt-dev/orion-belt/pkg/notify"
)

// Store defines the interface for database operations
type Store interface {
	// User operations
	CreateUser(ctx context.Context, user *common.User) error
	// CreateFirstUser creates user only if no user exists yet, atomically
	// across concurrent callers and server replicas; otherwise it returns
	// ErrAlreadyInitialized. Used for unauthenticated first-run bootstrap.
	CreateFirstUser(ctx context.Context, user *common.User) error
	GetUser(ctx context.Context, id string) (*common.User, error)
	GetUserByUsername(ctx context.Context, username string) (*common.User, error)
	UpdateUser(ctx context.Context, user *common.User) error
	DeleteUser(ctx context.Context, id string) error
	ListUsers(ctx context.Context, limit, offset int) ([]*common.User, error)

	// Machine operations
	CreateMachine(ctx context.Context, machine *common.Machine) error
	GetMachine(ctx context.Context, id string) (*common.Machine, error)
	GetMachineByName(ctx context.Context, name string) (*common.Machine, error)
	UpdateMachine(ctx context.Context, machine *common.Machine) error
	// SetMachineConnection records an agent connecting or disconnecting and
	// returns the machine's admin state, touching no admin-editable field.
	SetMachineConnection(ctx context.Context, id string, connected bool, seenAt *time.Time) (string, error)
	DeleteMachine(ctx context.Context, id string) error
	ListMachines(ctx context.Context, limit, offset int) ([]*common.Machine, error)
	ListActiveMachines(ctx context.Context) ([]*common.Machine, error)
	// ListMachineSessions returns every session on machineID, oldest first.
	// A hard delete records them in its audit entry before the rows go.
	ListMachineSessions(ctx context.Context, machineID string) ([]*common.Session, error)

	// Session operations
	CreateSession(ctx context.Context, session *common.Session) error
	GetSession(ctx context.Context, id string) (*common.Session, error)
	UpdateSession(ctx context.Context, session *common.Session) error
	ListSessions(ctx context.Context, limit, offset int) ([]*common.Session, error)
	ListActiveSessions(ctx context.Context) ([]*common.Session, error)
	ListUserSessions(ctx context.Context, userID string, limit, offset int) ([]*common.Session, error)
	EndSession(ctx context.Context, id string, endTime time.Time) error

	// Access request operations
	CreateAccessRequest(ctx context.Context, request *common.AccessRequest) error
	GetAccessRequest(ctx context.Context, id string) (*common.AccessRequest, error)
	UpdateAccessRequest(ctx context.Context, request *common.AccessRequest) error
	ListPendingAccessRequests(ctx context.Context) ([]*common.AccessRequest, error)
	ListUserAccessRequests(ctx context.Context, userID string, limit, offset int) ([]*common.AccessRequest, error)
	ListAllAccessRequests(ctx context.Context, limit, offset int) ([]*common.AccessRequest, error)
	// SetAccessRequestTicket records a ticket on a request that has none yet
	// and reports whether it did; an existing reference is never replaced.
	SetAccessRequestTicket(ctx context.Context, id, ticketRef string) (bool, error)

	// Permission operations
	CreatePermission(ctx context.Context, permission *common.Permission) error
	GetPermission(ctx context.Context, id string) (*common.Permission, error)
	UpdatePermission(ctx context.Context, permission *common.Permission) error
	DeletePermission(ctx context.Context, id string) error
	ListUserPermissions(ctx context.Context, userID string) ([]*common.Permission, error)
	ListMachinePermissions(ctx context.Context, machineID string) ([]*common.Permission, error)
	ListAllPermissions(ctx context.Context, limit, offset int) ([]*common.Permission, error)
	// SearchPermissions pages through active grants matching filter and
	// reports how many match in total.
	SearchPermissions(ctx context.Context, filter PermissionFilter) ([]*common.Permission, int, error)
	FindActivePermission(ctx context.Context, userID, machineID, accessType string) (*common.Permission, error)
	HasPermission(ctx context.Context, userID, machineID, accessType string) (bool, error)
	HasPermissionWithRemoteUser(ctx context.Context, userID, machineID, accessType, remoteUser string) (bool, error)
	// ListPermissionVersions returns current grants (expired included) and
	// archived versions that were later changed or revoked, newest first.
	ListPermissionVersions(ctx context.Context, limit int) ([]*common.PermissionVersion, error)
	// ListPairPermissions returns every grant a user holds on a machine,
	// expired ones included, newest first.
	ListPairPermissions(ctx context.Context, userID, machineID string) ([]*common.Permission, error)

	// Audit log operations
	CreateAuditLog(ctx context.Context, log *common.AuditLog) error
	ListAuditLogs(ctx context.Context, limit, offset int, filters map[string]interface{}) ([]*common.AuditLog, error)

	// Notification operations (in-app / web notifications)
	CreateNotification(ctx context.Context, n *common.Notification) error
	ListUserNotifications(ctx context.Context, userID string, limit, offset int) ([]*common.Notification, error)
	CountUnreadNotifications(ctx context.Context, userID string) (int, error)
	MarkNotificationRead(ctx context.Context, id, userID string) error
	MarkAllNotificationsRead(ctx context.Context, userID string) error
	GetNotificationPrefs(ctx context.Context, userID string) (*common.NotificationPrefs, error)
	UpsertNotificationPrefs(ctx context.Context, prefs *common.NotificationPrefs) error

	// Admin-set routing of access requests by risk (singleton). Get returns
	// nil, nil when no policy has been set.
	GetRiskPolicy(ctx context.Context) (*common.RiskPolicy, error)
	UpsertRiskPolicy(ctx context.Context, policy *common.RiskPolicy, updatedBy string) error

	// Admin-set anomaly detector thresholds (singleton). Get returns nil,
	// nil when none have been set.
	GetAnomalySettings(ctx context.Context) (*common.AnomalySettings, error)
	UpsertAnomalySettings(ctx context.Context, settings *common.AnomalySettings, updatedBy string) error

	// Admin-set rules for ticket references on access requests (singleton).
	// Get returns nil, nil when no policy has been set.
	GetTicketPolicy(ctx context.Context) (*common.TicketPolicy, error)
	UpsertTicketPolicy(ctx context.Context, policy *common.TicketPolicy, updatedBy string) error

	// Capability definitions: named, versioned capabilities admins define.
	// Every edit adds a version; archiving replaces deletion.
	CreateCapabilityDefinition(ctx context.Context, d *common.CapabilityDefinition, createdBy string) error
	UpdateCapabilityDefinition(ctx context.Context, d *common.CapabilityDefinition, expectedVersion int, updatedBy string) error
	ArchiveCapabilityDefinition(ctx context.Context, id, archivedBy string) (bool, error)
	GetCapabilityDefinition(ctx context.Context, id string) (*common.CapabilityDefinition, error)
	ListCapabilityDefinitions(ctx context.Context, includeArchived bool) ([]*common.CapabilityDefinition, error)
	ListCapabilityVersions(ctx context.Context, id string) ([]*common.CapabilityVersion, error)
	GetCapabilityVersion(ctx context.Context, id string, version int) (*common.CapabilityVersion, error)

	// Command allow and deny rules, enforced on every command run on a
	// machine they select.
	ListCommandRules(ctx context.Context) ([]*common.CommandRule, error)
	GetCommandRule(ctx context.Context, id string) (*common.CommandRule, error)
	CreateCommandRule(ctx context.Context, r *common.CommandRule) error
	UpdateCommandRule(ctx context.Context, r *common.CommandRule) error
	DeleteCommandRule(ctx context.Context, id string) error

	// Access roles: named bundles of grants, who holds each one, and which
	// grants each role justifies.
	ListAccessRoles(ctx context.Context) ([]*common.AccessRole, error)
	GetAccessRole(ctx context.Context, id string) (*common.AccessRole, error)
	CreateAccessRole(ctx context.Context, r *common.AccessRole) error
	UpdateAccessRole(ctx context.Context, r *common.AccessRole) error
	DeleteAccessRole(ctx context.Context, id string) error
	ListUserAccessRoleMembers(ctx context.Context, userID string) ([]*common.AccessRoleMember, error)
	ListAccessRoleUserIDs(ctx context.Context) ([]string, error)
	AddAccessRoleMember(ctx context.Context, m *common.AccessRoleMember) error
	RemoveAccessRoleMember(ctx context.Context, roleID, userID, source string) error
	ListAccessRoleGrants(ctx context.Context, userID string) ([]*common.AccessRoleGrant, error)
	LinkAccessRoleGrant(ctx context.Context, permissionID, roleID string) error
	UnlinkAccessRoleGrant(ctx context.Context, permissionID, roleID string) error

	// Identity-provider group mappings, the grants they made and what each
	// user's last provider sign-in said.
	ListIdPGroupMappings(ctx context.Context) ([]*common.IdPGroupMapping, error)
	GetIdPGroupMapping(ctx context.Context, id string) (*common.IdPGroupMapping, error)
	CreateIdPGroupMapping(ctx context.Context, m *common.IdPGroupMapping) error
	UpdateIdPGroupMapping(ctx context.Context, m *common.IdPGroupMapping) error
	DeleteIdPGroupMapping(ctx context.Context, id string) error
	ListIdPMappedGrants(ctx context.Context, userID string) ([]*common.IdPMappedGrant, error)
	LinkIdPMappedGrant(ctx context.Context, permissionID, mappingID string) error
	UnlinkIdPMappedGrant(ctx context.Context, permissionID, mappingID string) error
	GetIdPUserSync(ctx context.Context, userID string) (*common.IdPUserSync, error)
	PutIdPUserSync(ctx context.Context, sync *common.IdPUserSync) error
	ListIdPUserSyncs(ctx context.Context) ([]*common.IdPUserSync, error)

	// Sealed provider refresh tokens for the group poll.
	PutIdPRefreshToken(ctx context.Context, t *common.IdPRefreshToken) error
	ListIdPRefreshTokens(ctx context.Context) ([]*common.IdPRefreshToken, error)
	// UpdateIdPRefreshToken stores the poll's result for the version it
	// read: sealed replaces the token unless nil. It reports false, changing
	// nothing, when a sign-in wrote a newer version meanwhile.
	UpdateIdPRefreshToken(ctx context.Context, userID string, version int64, sealed []byte, polledAt time.Time) (bool, error)
	// DeleteIdPRefreshToken deletes the version read; false when it changed.
	DeleteIdPRefreshToken(ctx context.Context, userID string, version int64) (bool, error)
	// GetUserByIdPIdentity returns the user bound to a provider identity.
	GetUserByIdPIdentity(ctx context.Context, issuer, subject string) (*common.User, error)
	// BindIdPIdentity binds a provider identity to a user who has none for
	// that issuer. bound is true when this call created the binding;
	// ErrIdentityBound means the user, or the identity, is bound otherwise.
	BindIdPIdentity(ctx context.Context, userID, issuer, subject string) (bound bool, err error)
	// UnbindIdPIdentities removes a user's bindings, or everyone's when
	// userID is empty, and returns how many there were.
	UnbindIdPIdentities(ctx context.Context, userID string) (int64, error)
	// WithIdPPollLock runs fn while holding a lock shared by every replica,
	// so one poll round runs at a time. ran is false when another replica
	// holds it.
	WithIdPPollLock(ctx context.Context, fn func(context.Context) error) (ran bool, err error)

	// Admin-set boundary that user preferences are resolved within (singleton).
	GetNotificationPolicy(ctx context.Context) (*common.NotificationPolicy, error)
	UpsertNotificationPolicy(ctx context.Context, policy *common.NotificationPolicy) error

	// Admin-edited notification copy. Only overridden event types are stored;
	// anything absent falls back to the built-in template.
	ListNotificationTemplates(ctx context.Context) ([]*notify.Template, error)
	UpsertNotificationTemplate(ctx context.Context, tmpl *notify.Template) error
	DeleteNotificationTemplate(ctx context.Context, eventType string) error

	// Access request hygiene
	ExpireStalePendingAccessRequests(ctx context.Context, olderThan time.Duration) (int, error)

	// API Key operations
	CreateAPIKey(ctx context.Context, key *common.APIKey) error
	GetAPIKey(ctx context.Context, id string) (*common.APIKey, error)
	GetAPIKeyByHash(ctx context.Context, keyHash string) (*common.APIKey, error)
	ListUserAPIKeys(ctx context.Context, userID string) ([]*common.APIKey, error)
	UpdateAPIKeyLastUsed(ctx context.Context, id string, lastUsedAt time.Time) error
	RevokeAPIKey(ctx context.Context, id string) error
	DeleteAPIKey(ctx context.Context, id string) error

	// HTTP Session operations
	CreateHTTPSession(ctx context.Context, session *common.HTTPSession) error
	GetHTTPSession(ctx context.Context, id string) (*common.HTTPSession, error)
	GetHTTPSessionByToken(ctx context.Context, tokenHash string) (*common.HTTPSession, error)
	UpdateHTTPSessionLastSeen(ctx context.Context, id string, lastSeenAt time.Time) error
	DeleteHTTPSession(ctx context.Context, id string) error
	DeleteExpiredHTTPSessions(ctx context.Context) error

	// SSH keys (including FIDO/sk-*)
	CreateSSHKey(ctx context.Context, key *common.SSHKey) error
	ListUserSSHKeys(ctx context.Context, userID string) ([]*common.SSHKey, error)
	DeleteSSHKey(ctx context.Context, id string) error

	// WebAuthn / FIDO2
	CreateWebAuthnCredential(ctx context.Context, cred *common.WebAuthnCredential) error
	ListWebAuthnCredentials(ctx context.Context, userID string) ([]*common.WebAuthnCredential, error)
	GetWebAuthnCredentialByCredID(ctx context.Context, credID []byte) (*common.WebAuthnCredential, error)
	UpdateWebAuthnCredential(ctx context.Context, cred *common.WebAuthnCredential) error
	DeleteWebAuthnCredential(ctx context.Context, id string) error

	// Plugin settings (enabled state + dynamic config, editable from the UI)
	GetPluginSetting(ctx context.Context, name string) (*common.PluginSetting, error)
	ListPluginSettings(ctx context.Context) ([]*common.PluginSetting, error)
	UpsertPluginSetting(ctx context.Context, setting *common.PluginSetting) error

	// SSH Certificate Authority
	CreateCAKey(ctx context.Context, key *common.CAKey, privateKeyEncrypted []byte) error
	GetActiveCAKey(ctx context.Context, caType string) (*common.CAKey, []byte, error)
	ListCAKeys(ctx context.Context, caType string) ([]*common.CAKey, error)

	CreateSSHCertificate(ctx context.Context, cert *common.SSHCertificate) error
	GetSSHCertificateBySerial(ctx context.Context, serial string) (*common.SSHCertificate, error)
	ListSSHCertificates(ctx context.Context, filter common.SSHCertFilter, limit, offset int) ([]*common.SSHCertificate, error)
	ListRevokedCertSerials(ctx context.Context) ([]string, error)
	RevokeSSHCertificate(ctx context.Context, serial, revokedBy, reason string) error

	// Lifecycle
	Connect(ctx context.Context) error
	Close() error
	Ping(ctx context.Context) error
	Migrate(ctx context.Context) error
}

// Factory is a function that creates a new Store instance
type Factory func(connectionString string) (Store, error)

var factories = make(map[string]Factory)

// Register registers a database factory
func Register(driver string, factory Factory) {
	factories[driver] = factory
}

// NewStore creates a new Store instance based on the driver
func NewStore(driver, connectionString string) (Store, error) {
	factory, ok := factories[driver]
	if !ok {
		return nil, ErrUnsupportedDriver
	}
	return factory(connectionString)
}
