package sdk

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

func (c *Client) doRequestBytes(ctx context.Context, method, path string, body any, withAuth bool) ([]byte, error) {
	if ctx == nil {
		ctx = context.Background()
	}

	var reader io.Reader
	if body != nil {
		return nil, fmt.Errorf("binary request helper does not support request body")
	}

	req, err := http.NewRequestWithContext(ctx, method, c.fullURL(path), reader)
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	c.setUserAgent(req)

	if withAuth {
		if c.apiKey != "" {
			req.Header.Set("X-API-Key", c.apiKey)
		} else if c.sessionToken != "" {
			req.Header.Set("X-Session-Token", c.sessionToken)
		}
		if c.bearerToken != "" {
			req.Header.Set("Authorization", "Bearer "+c.bearerToken)
		}
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("request failed: %w", err)
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("read response: %w", err)
	}
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return nil, apiErrorFromBody(resp.StatusCode, respBody)
	}
	return respBody, nil
}

func addIntQuery(values url.Values, key string, n int) {
	if n > 0 {
		values.Set(key, strconv.Itoa(n))
	}
}

// Logout destroys the current HTTP session.
func (c *Client) Logout(ctx context.Context) error {
	return c.Do(ctx, http.MethodPost, "/logout", nil, nil)
}

// GetCurrentUser returns the /auth/me payload.
func (c *Client) GetCurrentUser(ctx context.Context) (*AuthUser, error) {
	var user AuthUser
	if err := c.Do(ctx, http.MethodGet, "/auth/me", nil, &user); err != nil {
		return nil, err
	}
	return &user, nil
}

// CreateAPIKey creates a new API key for the authenticated user.
func (c *Client) CreateAPIKey(ctx context.Context, req CreateAPIKeyRequest) (*CreateAPIKeyResponse, error) {
	var out CreateAPIKeyResponse
	if err := c.Do(ctx, http.MethodPost, "/api-keys", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// ListAPIKeys lists all API keys for the authenticated user.
func (c *Client) ListAPIKeys(ctx context.Context) ([]APIKey, error) {
	var out struct {
		APIKeys []APIKey `json:"api_keys"`
	}
	if err := c.Do(ctx, http.MethodGet, "/api-keys", nil, &out); err != nil {
		return nil, err
	}
	if out.APIKeys == nil {
		out.APIKeys = []APIKey{}
	}
	return out.APIKeys, nil
}

// RevokeAPIKey revokes a key by ID.
func (c *Client) RevokeAPIKey(ctx context.Context, keyID string) error {
	return c.Do(ctx, http.MethodPost, "/api-keys/"+keyID+"/revoke", nil, nil)
}

// DeleteAPIKey permanently deletes a key by ID.
func (c *Client) DeleteAPIKey(ctx context.Context, keyID string) error {
	return c.Do(ctx, http.MethodDelete, "/api-keys/"+keyID, nil, nil)
}

// ListUsers returns users visible to the caller.
func (c *Client) ListUsers(ctx context.Context) ([]User, error) {
	var out []User
	if err := c.Do(ctx, http.MethodGet, "/users", nil, &out); err != nil {
		return nil, err
	}
	if out == nil {
		out = []User{}
	}
	return out, nil
}

// GetUser returns a user by ID.
func (c *Client) GetUser(ctx context.Context, userID string) (*User, error) {
	var out User
	if err := c.Do(ctx, http.MethodGet, "/users/"+userID, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// ListAccessRequests lists access requests, optionally filtered by status.
func (c *Client) ListAccessRequests(ctx context.Context, status string) ([]AccessRequest, error) {
	path := "/access-requests"
	if strings.TrimSpace(status) != "" {
		path += "?status=" + url.QueryEscape(status)
	}
	var out []AccessRequest
	if err := c.Do(ctx, http.MethodGet, path, nil, &out); err != nil {
		return nil, err
	}
	if out == nil {
		out = []AccessRequest{}
	}
	return out, nil
}

// ListSessions lists sessions, optionally filtered by status.
func (c *Client) ListSessions(ctx context.Context, status string) ([]Session, error) {
	path := "/sessions"
	if strings.TrimSpace(status) != "" {
		path += "?status=" + url.QueryEscape(status)
	}
	var out []Session
	if err := c.Do(ctx, http.MethodGet, path, nil, &out); err != nil {
		return nil, err
	}
	if out == nil {
		out = []Session{}
	}
	return out, nil
}

// ListActiveSessions lists active sessions.
func (c *Client) ListActiveSessions(ctx context.Context) ([]Session, error) {
	var out []Session
	if err := c.Do(ctx, http.MethodGet, "/sessions/active", nil, &out); err != nil {
		return nil, err
	}
	if out == nil {
		out = []Session{}
	}
	return out, nil
}

// GetSession fetches a session by ID.
func (c *Client) GetSession(ctx context.Context, sessionID string) (*Session, error) {
	var out Session
	if err := c.Do(ctx, http.MethodGet, "/sessions/"+sessionID, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// GetSessionContent downloads raw session content bytes.
func (c *Client) GetSessionContent(ctx context.Context, sessionID string) ([]byte, error) {
	return c.doRequestBytes(ctx, http.MethodGet, "/sessions/"+sessionID+"/content", nil, true)
}

// ListAuditLogs lists audit logs and clamps limit server-side.
func (c *Client) ListAuditLogs(ctx context.Context, limit int) ([]AuditLog, error) {
	path := "/audit-logs"
	if limit > 0 {
		path += "?limit=" + strconv.Itoa(limit)
	}
	var out []AuditLog
	if err := c.Do(ctx, http.MethodGet, path, nil, &out); err != nil {
		return nil, err
	}
	if out == nil {
		out = []AuditLog{}
	}
	return out, nil
}

// ExportReport downloads report bytes by report name and optional format.
// Format examples: csv, pdf, siem.
func (c *Client) ExportReport(ctx context.Context, reportName, format string) ([]byte, error) {
	return c.ExportReportWithParams(ctx, reportName, format, nil)
}

// ExportReportWithParams is ExportReport with extra query parameters, such as
// from/to for the soc2-access and pci-admin-activity reports or as_of for
// iso27001-access-review.
func (c *Client) ExportReportWithParams(ctx context.Context, reportName, format string, params url.Values) ([]byte, error) {
	values := url.Values{}
	for k, v := range params {
		values[k] = v
	}
	if strings.TrimSpace(format) != "" {
		values.Set("format", format)
	}
	path := "/reports/" + url.PathEscape(reportName) + "/export"
	if encoded := values.Encode(); encoded != "" {
		path += "?" + encoded
	}
	return c.doRequestBytes(ctx, http.MethodGet, path, nil, true)
}

// ExplainAccess says whether a user may reach machine (name or ID) as
// remoteUser, and which grants, requests or role decide it. accessType
// defaults to ssh; user (name or ID) defaults to the caller.
func (c *Client) ExplainAccess(ctx context.Context, machine, remoteUser, accessType, user string) (*AccessExplanation, error) {
	q := url.Values{"machine": {machine}, "remote_user": {remoteUser}}
	if t := strings.TrimSpace(accessType); t != "" {
		q.Set("access_type", t)
	}
	if u := strings.TrimSpace(user); u != "" {
		q.Set("user", u)
	}
	var out AccessExplanation
	if err := c.Do(ctx, http.MethodGet, "/access/explain?"+q.Encode(), nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// ListAnomalies returns sessions flagged as unusual, newest first. limit <= 0
// uses the server default; userID narrows to one user.
func (c *Client) ListAnomalies(ctx context.Context, limit int, userID string) ([]AccessAnomaly, error) {
	values := url.Values{}
	addIntQuery(values, "limit", limit)
	if u := strings.TrimSpace(userID); u != "" {
		values.Set("user_id", u)
	}
	path := "/anomalies"
	if encoded := values.Encode(); encoded != "" {
		path += "?" + encoded
	}
	var out []AccessAnomaly
	if err := c.Do(ctx, http.MethodGet, path, nil, &out); err != nil {
		return nil, err
	}
	if out == nil {
		out = []AccessAnomaly{}
	}
	return out, nil
}

// GetUsageDashboard returns windowed operational usage analytics.
func (c *Client) GetUsageDashboard(ctx context.Context, windowHours, top int) (*UsageDashboard, error) {
	values := url.Values{}
	addIntQuery(values, "window_hours", windowHours)
	addIntQuery(values, "top", top)
	path := "/dashboard/usage"
	if encoded := values.Encode(); encoded != "" {
		path += "?" + encoded
	}
	var out UsageDashboard
	if err := c.Do(ctx, http.MethodGet, path, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// ListNotifications lists in-app notifications for the current user.
func (c *Client) ListNotifications(ctx context.Context, limit int) ([]Notification, error) {
	path := "/notifications"
	if limit > 0 {
		path += "?limit=" + strconv.Itoa(limit)
	}
	var out []Notification
	if err := c.Do(ctx, http.MethodGet, path, nil, &out); err != nil {
		return nil, err
	}
	if out == nil {
		out = []Notification{}
	}
	return out, nil
}

// UnreadNotificationCount returns unread notification count.
func (c *Client) UnreadNotificationCount(ctx context.Context) (int, error) {
	var out struct {
		Unread int `json:"unread"`
	}
	if err := c.Do(ctx, http.MethodGet, "/notifications/unread-count", nil, &out); err != nil {
		return 0, err
	}
	return out.Unread, nil
}

// MarkNotificationRead marks one notification as read.
func (c *Client) MarkNotificationRead(ctx context.Context, notificationID string) error {
	return c.Do(ctx, http.MethodPost, "/notifications/"+notificationID+"/read", nil, nil)
}

// MarkAllNotificationsRead marks all notifications read for the current user.
func (c *Client) MarkAllNotificationsRead(ctx context.Context) error {
	return c.Do(ctx, http.MethodPost, "/notifications/read-all", nil, nil)
}

// GetNotificationPrefs fetches channel preferences for the current user.
//
// The server resolves these against an admin policy; use
// GetNotificationPrefsWithBounds when you need to know what that policy allows.
func (c *Client) GetNotificationPrefs(ctx context.Context) (*NotificationPrefs, error) {
	var prefs NotificationPrefs
	if err := c.Do(ctx, http.MethodGet, "/notifications/prefs", nil, &prefs); err != nil {
		return nil, err
	}
	return &prefs, nil
}

// PutNotificationPrefs upserts channel preferences for the current user.
//
// Preferences outside the admin policy are clamped rather than rejected, so
// what is stored can differ from what was sent. Use PutNotificationPrefsWithBounds
// to see whether that happened.
func (c *Client) PutNotificationPrefs(ctx context.Context, prefs NotificationPrefs) (*NotificationPrefs, error) {
	var out NotificationPrefs
	if err := c.Do(ctx, http.MethodPut, "/notifications/prefs", prefs, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// GetNotificationPrefsWithBounds fetches the current user's preferences along
// with the admin bounds they were resolved within.
func (c *Client) GetNotificationPrefsWithBounds(ctx context.Context) (*NotificationPrefsResult, error) {
	var out NotificationPrefsResult
	if err := c.Do(ctx, http.MethodGet, "/notifications/prefs", nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// PutNotificationPrefsWithBounds upserts preferences and reports the admin
// bounds applied, including whether the submission had to be adjusted to fit.
func (c *Client) PutNotificationPrefsWithBounds(ctx context.Context, prefs NotificationPrefs) (*NotificationPrefsResult, error) {
	var out NotificationPrefsResult
	if err := c.Do(ctx, http.MethodPut, "/notifications/prefs", prefs, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// GetNotificationPolicy returns the admin-set boundary that per-user
// preferences are resolved within, together with the channels and event types
// this server build knows about. Admin-only.
func (c *Client) GetNotificationPolicy(ctx context.Context) (*NotificationPolicyResult, error) {
	var out NotificationPolicyResult
	if err := c.Do(ctx, http.MethodGet, "/admin/notifications/policy", nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// PutNotificationPolicy replaces the notification policy. Admin-only.
//
// The submitted policy replaces the stored one outright, so send the complete
// document rather than the fields being changed.
func (c *Client) PutNotificationPolicy(ctx context.Context, policy NotificationPolicy) (*NotificationPolicy, error) {
	var out NotificationPolicy
	if err := c.Do(ctx, http.MethodPut, "/admin/notifications/policy", policy, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// GetRiskPolicy returns the access-request risk policy (all rules off when
// none has been set). Admins and operators.
func (c *Client) GetRiskPolicy(ctx context.Context) (*RiskPolicy, error) {
	var out RiskPolicy
	if err := c.Do(ctx, http.MethodGet, "/admin/risk-policy", nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// PutRiskPolicy replaces the risk policy outright. Admin-only.
func (c *Client) PutRiskPolicy(ctx context.Context, policy RiskPolicy) (*RiskPolicy, error) {
	var out RiskPolicy
	if err := c.Do(ctx, http.MethodPut, "/admin/risk-policy", policy, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// GetAnomalySettings returns the anomaly detector's thresholds (the
// defaults when none have been set). Admins and operators.
func (c *Client) GetAnomalySettings(ctx context.Context) (*AnomalySettings, error) {
	var out AnomalySettings
	if err := c.Do(ctx, http.MethodGet, "/admin/anomaly-settings", nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// PutAnomalySettings replaces the anomaly thresholds; they apply to the next
// session. Admin-only.
func (c *Client) PutAnomalySettings(ctx context.Context, settings AnomalySettings) (*AnomalySettings, error) {
	var out AnomalySettings
	if err := c.Do(ctx, http.MethodPut, "/admin/anomaly-settings", settings, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// PreviewAnomalySettings replays recent sessions under the thresholds in
// force and under settings, without saving anything. Admins and operators.
func (c *Client) PreviewAnomalySettings(ctx context.Context, settings AnomalySettings) (*AnomalyPreview, error) {
	var out AnomalyPreview
	if err := c.Do(ctx, http.MethodPost, "/admin/anomaly-settings/preview", settings, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// GetTicketPolicy returns the rules for ticket references on access
// requests. Any signed-in user may read it.
func (c *Client) GetTicketPolicy(ctx context.Context) (*TicketPolicy, error) {
	var out TicketPolicy
	if err := c.Do(ctx, http.MethodGet, "/ticket-policy", nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// PutTicketPolicy replaces the ticket policy. Admin-only.
func (c *Client) PutTicketPolicy(ctx context.Context, policy TicketPolicy) (*TicketPolicy, error) {
	var out TicketPolicy
	if err := c.Do(ctx, http.MethodPut, "/admin/ticket-policy", policy, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// ListCapabilityDefinitions returns capability definitions by name; archived
// ones only when includeArchived is set.
func (c *Client) ListCapabilityDefinitions(ctx context.Context, includeArchived bool) ([]CapabilityDefinition, error) {
	path := "/capability-definitions"
	if includeArchived {
		path += "?archived=true"
	}
	var out []CapabilityDefinition
	if err := c.Do(ctx, http.MethodGet, path, nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// GetCapabilityDefinition returns a capability definition in its current
// version.
func (c *Client) GetCapabilityDefinition(ctx context.Context, id string) (*CapabilityDefinition, error) {
	var out CapabilityDefinition
	if err := c.Do(ctx, http.MethodGet, "/capability-definitions/"+url.PathEscape(id), nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// ListCapabilityVersions returns every version of a definition, newest first.
func (c *Client) ListCapabilityVersions(ctx context.Context, id string) ([]CapabilityVersion, error) {
	var out []CapabilityVersion
	if err := c.Do(ctx, http.MethodGet, "/capability-definitions/"+url.PathEscape(id)+"/versions", nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// GetCapabilityVersion returns one version of a definition, archived or not.
func (c *Client) GetCapabilityVersion(ctx context.Context, id string, version int) (*CapabilityVersion, error) {
	var out CapabilityVersion
	path := "/capability-definitions/" + url.PathEscape(id) + "/versions/" + strconv.Itoa(version)
	if err := c.Do(ctx, http.MethodGet, path, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// CreateCapabilityDefinition stores a new definition as version 1. Admins and
// operators.
func (c *Client) CreateCapabilityDefinition(ctx context.Context, in CapabilityDefinitionInput) (*CapabilityDefinition, error) {
	var out CapabilityDefinition
	if err := c.Do(ctx, http.MethodPost, "/admin/capability-definitions", in, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// UpdateCapabilityDefinition replaces a definition, adding a version.
// in.Version must be the current version, or the server answers 409.
func (c *Client) UpdateCapabilityDefinition(ctx context.Context, id string, in CapabilityDefinitionInput) (*CapabilityDefinition, error) {
	var out CapabilityDefinition
	if err := c.Do(ctx, http.MethodPut, "/admin/capability-definitions/"+url.PathEscape(id), in, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// ArchiveCapabilityDefinition hides a definition from new use; its versions
// stay readable.
func (c *Client) ArchiveCapabilityDefinition(ctx context.Context, id string) (*CapabilityDefinition, error) {
	var out CapabilityDefinition
	if err := c.Do(ctx, http.MethodDelete, "/admin/capability-definitions/"+url.PathEscape(id), nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// ListIdPGroupMappings returns the identity-provider group mappings.
// Admins and operators.
func (c *Client) ListIdPGroupMappings(ctx context.Context) ([]IdPGroupMapping, error) {
	var out []IdPGroupMapping
	if err := c.Do(ctx, http.MethodGet, "/admin/idp-group-mappings", nil, &out); err != nil {
		return nil, err
	}
	if out == nil {
		out = []IdPGroupMapping{}
	}
	return out, nil
}

// CreateIdPGroupMapping adds a mapping and applies it to every user who has
// signed in through the provider. Admin-only.
func (c *Client) CreateIdPGroupMapping(ctx context.Context, in IdPGroupMappingInput) (*IdPGroupMapping, error) {
	var out IdPGroupMapping
	if err := c.Do(ctx, http.MethodPost, "/admin/idp-group-mappings", in, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// UpdateIdPGroupMapping replaces a mapping and applies the change.
// Admin-only.
func (c *Client) UpdateIdPGroupMapping(ctx context.Context, id string, in IdPGroupMappingInput) (*IdPGroupMapping, error) {
	var out IdPGroupMapping
	if err := c.Do(ctx, http.MethodPut, "/admin/idp-group-mappings/"+url.PathEscape(id), in, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// DeleteIdPGroupMapping removes the access a mapping gave, then the
// mapping. Admin-only.
func (c *Client) DeleteIdPGroupMapping(ctx context.Context, id string) error {
	return c.Do(ctx, http.MethodDelete, "/admin/idp-group-mappings/"+url.PathEscape(id), nil, nil)
}

// ListAccessRoles returns every access role with its members. Admins and
// operators.
func (c *Client) ListAccessRoles(ctx context.Context) ([]AccessRole, error) {
	var out []AccessRole
	if err := c.Do(ctx, http.MethodGet, "/admin/access-roles", nil, &out); err != nil {
		return nil, err
	}
	if out == nil {
		out = []AccessRole{}
	}
	return out, nil
}

// GetAccessRole returns one access role with its members. Admins and
// operators.
func (c *Client) GetAccessRole(ctx context.Context, id string) (*AccessRole, error) {
	var out AccessRole
	if err := c.Do(ctx, http.MethodGet, "/admin/access-roles/"+url.PathEscape(id), nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// CreateAccessRole adds an access role. Admin-only.
func (c *Client) CreateAccessRole(ctx context.Context, in AccessRoleInput) (*AccessRole, error) {
	var out AccessRole
	if err := c.Do(ctx, http.MethodPost, "/admin/access-roles", in, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// UpdateAccessRole replaces an access role and applies the change to
// everyone holding it. Admin-only.
func (c *Client) UpdateAccessRole(ctx context.Context, id string, in AccessRoleInput) (*AccessRole, error) {
	var out AccessRole
	if err := c.Do(ctx, http.MethodPut, "/admin/access-roles/"+url.PathEscape(id), in, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// DeleteAccessRole revokes the grants an access role gave, then deletes it.
// Admin-only.
func (c *Client) DeleteAccessRole(ctx context.Context, id string) error {
	return c.Do(ctx, http.MethodDelete, "/admin/access-roles/"+url.PathEscape(id), nil, nil)
}

// AssignAccessRole gives a user an access role directly. Admin-only.
func (c *Client) AssignAccessRole(ctx context.Context, roleID, userID string) (*AccessRole, error) {
	var out AccessRole
	if err := c.Do(ctx, http.MethodPut, "/admin/access-roles/"+url.PathEscape(roleID)+"/members/"+url.PathEscape(userID), nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// UnassignAccessRole removes a direct assignment and the grants it gave.
// Admin-only.
func (c *Client) UnassignAccessRole(ctx context.Context, roleID, userID string) (*AccessRole, error) {
	var out AccessRole
	if err := c.Do(ctx, http.MethodDelete, "/admin/access-roles/"+url.PathEscape(roleID)+"/members/"+url.PathEscape(userID), nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// ListCommandRules returns every command rule. Admins and operators.
func (c *Client) ListCommandRules(ctx context.Context) ([]CommandRule, error) {
	var out []CommandRule
	if err := c.Do(ctx, http.MethodGet, "/admin/command-rules", nil, &out); err != nil {
		return nil, err
	}
	if out == nil {
		out = []CommandRule{}
	}
	return out, nil
}

// CreateCommandRule adds a command rule; it applies to the next command.
// Admin-only.
func (c *Client) CreateCommandRule(ctx context.Context, in CommandRuleInput) (*CommandRule, error) {
	var out CommandRule
	if err := c.Do(ctx, http.MethodPost, "/admin/command-rules", in, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// UpdateCommandRule replaces a command rule. Admin-only.
func (c *Client) UpdateCommandRule(ctx context.Context, id string, in CommandRuleInput) (*CommandRule, error) {
	var out CommandRule
	if err := c.Do(ctx, http.MethodPut, "/admin/command-rules/"+url.PathEscape(id), in, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// DeleteCommandRule removes a command rule. Admin-only.
func (c *Client) DeleteCommandRule(ctx context.Context, id string) error {
	return c.Do(ctx, http.MethodDelete, "/admin/command-rules/"+url.PathEscape(id), nil, nil)
}

// CheckCommand reports what the command rules would decide for command on
// machine (name or ID); an empty command is an interactive shell. Nothing
// runs. Admins and operators.
func (c *Client) CheckCommand(ctx context.Context, machine, command string) (*CommandCheck, error) {
	var out CommandCheck
	body := map[string]string{"machine": machine, "command": command}
	if err := c.Do(ctx, http.MethodPost, "/admin/command-rules/check", body, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// ListNotificationTemplates returns the copy for every templatable event,
// each with its built-in default and supported placeholders. Admin-only.
func (c *Client) ListNotificationTemplates(ctx context.Context) ([]NotificationTemplateEntry, error) {
	var out struct {
		Templates []NotificationTemplateEntry `json:"templates"`
	}
	if err := c.Do(ctx, http.MethodGet, "/admin/notifications/templates", nil, &out); err != nil {
		return nil, err
	}
	if out.Templates == nil {
		out.Templates = []NotificationTemplateEntry{}
	}
	return out.Templates, nil
}

// PutNotificationTemplate overrides the copy for one event. Admin-only.
//
// The event in the path wins: the server rejects a body naming a different
// one rather than guessing which was meant.
func (c *Client) PutNotificationTemplate(ctx context.Context, event string, tmpl NotificationTemplate) (*NotificationTemplate, error) {
	tmpl.EventType = event
	var out NotificationTemplate
	if err := c.Do(ctx, http.MethodPut, "/admin/notifications/templates/"+url.PathEscape(event), tmpl, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// DeleteNotificationTemplate drops an event's override, returning it to the
// built-in copy. Admin-only.
func (c *Client) DeleteNotificationTemplate(ctx context.Context, event string) error {
	return c.Do(ctx, http.MethodDelete, "/admin/notifications/templates/"+url.PathEscape(event), nil, nil)
}

// GetGatewayInfo returns the addresses the gateway advertises to clients and
// agents. It needs no authentication, so it also works before a client has
// credentials.
func (c *Client) GetGatewayInfo(ctx context.Context) (*GatewayInfo, error) {
	var out GatewayInfo
	if err := c.DoPublic(ctx, http.MethodGet, "/api/v1/gateway-info", nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// GetOIDCInfo reports whether the web console offers single sign-on and
// how to start it. It needs no authentication.
func (c *Client) GetOIDCInfo(ctx context.Context) (*OIDCInfo, error) {
	var out OIDCInfo
	if err := c.DoPublic(ctx, http.MethodGet, "/api/v1/public/auth/oidc", nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// OIDCLoginURL is where a browser starts single sign-on. The login and its
// callback are browser redirects that set and check a cookie, so the SDK
// gives the URL to open rather than calling them.
func (c *Client) OIDCLoginURL() string {
	return c.fullURL("/api/v1/public/auth/oidc/login")
}

// GetSetupStatus returns first-run setup checklist status.
func (c *Client) GetSetupStatus(ctx context.Context) (*SetupStatus, error) {
	var out SetupStatus
	if err := c.Do(ctx, http.MethodGet, "/setup/status", nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// ListCapabilities returns the capability catalog: what the caller holds or
// could request. scope is "related" (default, machines tied to the user) or
// "all". userID asks on behalf of another user, which requires an admin,
// operator or auditor caller; leave it empty for yourself.
func (c *Client) ListCapabilities(ctx context.Context, scope, userID string) (*CapabilityCatalog, error) {
	q := url.Values{}
	if s := strings.TrimSpace(scope); s != "" {
		q.Set("scope", s)
	}
	if u := strings.TrimSpace(userID); u != "" {
		q.Set("user_id", u)
	}
	path := "/capabilities"
	if len(q) > 0 {
		path += "?" + q.Encode()
	}
	var out CapabilityCatalog
	if err := c.Do(ctx, http.MethodGet, path, nil, &out); err != nil {
		return nil, err
	}
	if out.Capabilities == nil {
		out.Capabilities = []Capability{}
	}
	return &out, nil
}
