package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/gin-gonic/gin"
	"github.com/orion-belt-dev/orion-belt/pkg/apperr"
	"github.com/orion-belt-dev/orion-belt/pkg/common"
	"github.com/orion-belt-dev/orion-belt/pkg/database"
)

// idpMachinePage is how many machines a sync reads per query when a mapping
// selects machines by tag.
const idpMachinePage = 500

// normalizeProvision trims the provisioning rules and refuses rules that
// would admit every account the provider knows.
func normalizeProvision(p *common.OIDCProvisionConfig) error {
	clean := func(in []string, lower bool) []string {
		out := make([]string, 0, len(in))
		for _, v := range in {
			v = strings.TrimSpace(v)
			if lower {
				v = strings.ToLower(strings.TrimPrefix(v, "@"))
			}
			if v != "" && !slices.Contains(out, v) {
				out = append(out, v)
			}
		}
		return out
	}
	p.AllowedDomains = clean(p.AllowedDomains, true)
	p.AllowedGroups = clean(p.AllowedGroups, false)
	p.DeniedGroups = clean(p.DeniedGroups, false)
	if p.Enabled && len(p.AllowedDomains) == 0 && len(p.AllowedGroups) == 0 {
		return errors.New("auth.oidc.provision needs allowed_domains or allowed_groups")
	}
	return nil
}

// provisionRefusal says why the provisioning rules refuse a sign-in, or ""
// when they admit it.
func provisionRefusal(p common.OIDCProvisionConfig, claims map[string]any, groups []string) string {
	for _, g := range p.DeniedGroups {
		if slices.Contains(groups, g) {
			return "denied_group"
		}
	}
	if len(p.AllowedDomains) > 0 {
		email, _ := claims["email"].(string)
		verified, _ := claims["email_verified"].(bool)
		at := strings.LastIndexByte(email, '@')
		if !verified || at < 0 || !slices.Contains(p.AllowedDomains, strings.ToLower(email[at+1:])) {
			return "domain"
		}
	}
	if len(p.AllowedGroups) > 0 && !slices.ContainsFunc(p.AllowedGroups, func(g string) bool { return slices.Contains(groups, g) }) {
		return "group"
	}
	return ""
}

// provisionableUsername reports whether name can be an account the gateway
// can sign in over SSH: the login name is parsed as user+target, so a '+'
// would point at another account, and whitespace or control characters
// cannot be typed as an SSH user.
func provisionableUsername(name string) bool {
	return name != "" && len(name) <= 255 &&
		!strings.ContainsAny(name, "+%") &&
		strings.IndexFunc(name, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) < 0
}

// provisionOIDCUser creates the local account for a first sign-in the rules
// admit. It returns the user, or a sign-in error code when refused.
func (s *APIServer) provisionOIDCUser(c *gin.Context, username string, claims map[string]any, groups []string, meta map[string]interface{}) (*common.User, string) {
	cfg := s.oidc.cfg.Provision
	if !cfg.Enabled {
		meta["reason"] = "no_account"
		s.recordAuditAs(c, "", "auth.login.oidc.denied", "oidc", meta)
		return nil, ssoErrNoAccount
	}
	if reason := provisionRefusal(cfg, claims, groups); reason != "" {
		meta["reason"] = "provision_" + reason
		s.recordAuditAs(c, "", "auth.login.oidc.denied", "oidc", meta)
		return nil, ssoErrNoAccount
	}
	if !provisionableUsername(username) {
		meta["reason"] = "provision_username"
		s.recordAuditAs(c, "", "auth.login.oidc.denied", "oidc", meta)
		return nil, ssoErrNoAccount
	}
	email := ""
	if verified, _ := claims["email_verified"].(bool); verified {
		email, _ = claims["email"].(string)
	}
	ctx := c.Request.Context()
	user := common.NewUser(username, strings.TrimSpace(email), "", false)
	if err := s.store.CreateUser(ctx, user); err != nil {
		// Two first sign-ins racing: the other one created the account.
		if existing, getErr := s.store.GetUserByUsername(ctx, username); getErr == nil {
			return existing, ""
		}
		s.logger.Error("OIDC provisioning failed: %v", err)
		return nil, ssoErrUnavailable
	}
	s.recordAuditAs(c, user.ID, "user.provision", "user:"+user.ID, map[string]interface{}{
		"username": user.Username,
		"role":     user.Role,
		"method":   "oidc",
		"issuer":   meta["issuer"],
		"subject":  meta["subject"],
		"groups":   groups,
	})
	return user, ""
}

// idpSync applies mappings to one user. actor is who the audit entries are
// attributed to: the user on sign-in, the admin on a mapping change, nobody
// for the background poll. ip is the caller's address, if there is one.
type idpSync struct {
	s        *APIServer
	ctx      context.Context
	ip       string
	actor    string
	trigger  map[string]interface{}
	machines []*common.Machine
	// fromRoles is set when an access role sync started this one, so it does
	// not start a role sync in turn.
	fromRoles bool
}

// syncIdPUser brings user's mapped role and grants in line with groups and
// records the groups for later mapping changes.
func (s *APIServer) syncIdPUser(c *gin.Context, actor string, user *common.User, groups []string, mappings []*common.IdPGroupMapping, trigger map[string]interface{}) error {
	s.idpMu.Lock()
	defer s.idpMu.Unlock()
	sy := &idpSync{s: s, ctx: c.Request.Context(), ip: c.ClientIP(), actor: actor, trigger: trigger}
	return sy.user(user, groups, mappings)
}

// resyncIdPUsers applies mappings to every user who has signed in through
// the provider, from the groups their last sign-in listed. It returns how
// many users were synced.
func (s *APIServer) resyncIdPUsers(c *gin.Context, mappings []*common.IdPGroupMapping, trigger map[string]interface{}) (int, error) {
	s.idpMu.Lock()
	defer s.idpMu.Unlock()
	ctx := c.Request.Context()
	syncs, err := s.store.ListIdPUserSyncs(ctx)
	if err != nil {
		return 0, err
	}
	sy := &idpSync{s: s, ctx: ctx, ip: c.ClientIP(), actor: c.GetString("user_id"), trigger: trigger}
	var errs []error
	n := 0
	for _, rec := range syncs {
		user, err := s.store.GetUser(ctx, rec.UserID)
		if err != nil {
			errs = append(errs, fmt.Errorf("user %s: %w", rec.UserID, err))
			continue
		}
		if err := sy.user(user, rec.Groups, mappings); err != nil {
			errs = append(errs, fmt.Errorf("user %s: %w", user.Username, err))
			continue
		}
		n++
	}
	return n, errors.Join(errs...)
}

func (sy *idpSync) allMachines(ctx context.Context) ([]*common.Machine, error) {
	if sy.machines != nil {
		return sy.machines, nil
	}
	all, err := sy.s.allMachines(ctx)
	if err != nil {
		return nil, err
	}
	sy.machines = all
	return all, nil
}

func (sy *idpSync) audit(action, resource string, meta map[string]interface{}) {
	for k, v := range sy.trigger {
		meta[k] = v
	}
	sy.s.recordAuditCtx(sy.ctx, sy.ip, sy.actor, action, resource, meta)
}

func (sy *idpSync) user(user *common.User, groups []string, mappings []*common.IdPGroupMapping) error {
	ctx := sy.ctx
	s := sy.s
	matched := make([]*common.IdPGroupMapping, 0, len(mappings))
	for _, m := range mappings {
		if slices.Contains(groups, m.Group) {
			matched = append(matched, m)
		}
	}

	wanted := map[grantKey]*wantedGrant{}
	for _, m := range matched {
		if m.Grant == nil {
			continue
		}
		machines, err := sy.allMachines(ctx)
		if err != nil {
			return fmt.Errorf("list machines: %w", err)
		}
		for _, machine := range machines {
			if m.Grant.Matches(machine) {
				want(wanted, grantKey{machine.ID, m.Grant.AccessType}, m.Grant.RemoteUsers, m.ID)
			}
		}
	}

	links, err := s.store.ListIdPMappedGrants(ctx, user.ID)
	if err != nil {
		return err
	}
	current := make([]linkedGrant, 0, len(links))
	for _, l := range links {
		current = append(current, linkedGrant{l.PermissionID, l.MappingID, l.MachineID, l.AccessType, l.RemoteUsers})
	}
	var errs []error
	if _, err := s.reconcileGrants(ctx, sy.audit, user.ID, wanted, current, grantLinker{
		link:        s.store.LinkIdPMappedGrant,
		unlink:      s.store.UnlinkIdPMappedGrant,
		auditPrefix: "idp.grant",
		sourcesKey:  "mappings",
		extra:       map[string]interface{}{"groups": groups},
	}); err != nil {
		errs = append(errs, err)
	}

	mappedRole, err := sy.role(user, groups, matched)
	if err != nil {
		errs = append(errs, err)
	}
	if err := s.store.PutIdPUserSync(ctx, &common.IdPUserSync{
		UserID: user.ID, Groups: groups, MappedRole: mappedRole, SyncedAt: time.Now().UTC(),
	}); err != nil {
		errs = append(errs, err)
	}
	if err := sy.accessRoles(user, groups, matched); err != nil {
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

// accessRoles gives user the access roles the matching mappings name and
// takes away those an earlier sync gave that no mapping names now, then
// applies the user's access roles. That last step also restores role grants
// an IdP revoke took away when both covered the same machine.
func (sy *idpSync) accessRoles(user *common.User, groups []string, matched []*common.IdPGroupMapping) error {
	ctx := sy.ctx
	desired := map[string]bool{}
	for _, m := range matched {
		if m.AccessRoleID != "" {
			desired[m.AccessRoleID] = true
		}
	}
	members, err := sy.s.store.ListUserAccessRoleMembers(ctx, user.ID)
	if err != nil {
		return err
	}
	var errs []error
	have := map[string]bool{}
	for _, m := range members {
		if m.Source != common.AccessRoleSourceIdP {
			continue
		}
		have[m.RoleID] = true
		if desired[m.RoleID] {
			continue
		}
		if err := sy.s.store.RemoveAccessRoleMember(ctx, m.RoleID, user.ID, common.AccessRoleSourceIdP); err != nil {
			errs = append(errs, err)
			continue
		}
		sy.audit("idp.access_role.remove", "access_role:"+m.RoleID, map[string]interface{}{"user_id": user.ID, "groups": groups})
	}
	for roleID := range desired {
		if have[roleID] {
			continue
		}
		if err := sy.s.store.AddAccessRoleMember(ctx, &common.AccessRoleMember{
			RoleID: roleID, UserID: user.ID, Source: common.AccessRoleSourceIdP,
		}); err != nil {
			errs = append(errs, err)
			continue
		}
		sy.audit("idp.access_role.add", "access_role:"+roleID, map[string]interface{}{"user_id": user.ID, "groups": groups})
	}
	if !sy.fromRoles {
		rs := &roleSync{s: sy.s, ctx: ctx, ip: sy.ip, actor: sy.actor, trigger: sy.trigger, machines: sy.machines, fromIdP: true}
		if err := rs.user(user.ID); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// role applies the highest role the matching mappings give. A mapping only
// raises a role; it lowers one only when an earlier sync gave it and no
// admin has changed it since. It returns the role the sync now owns, or "".
func (sy *idpSync) role(user *common.User, groups []string, matched []*common.IdPGroupMapping) (string, error) {
	ctx := sy.ctx
	desired := ""
	for _, m := range matched {
		if common.RoleRank(m.Role) > common.RoleRank(desired) {
			desired = m.Role
		}
	}
	prev := ""
	if rec, err := sy.s.store.GetIdPUserSync(ctx, user.ID); err == nil {
		prev = rec.MappedRole
	} else if !errors.Is(err, database.ErrNotFound) {
		return "", err
	}
	current := user.EffectiveRole()
	owned := prev != "" && current == prev
	target := current
	switch {
	case desired != "" && common.RoleRank(desired) > common.RoleRank(current):
		target = desired
	case owned && desired != current:
		target = desired
		if target == "" {
			target = common.RoleUser
		}
	}
	if target != current {
		user.Role = target
		user.IsAdmin = target == common.RoleAdmin
		user.UpdatedAt = time.Now()
		if err := sy.s.store.UpdateUser(ctx, user); err != nil {
			return prev, err
		}
		sy.audit("idp.role.change", "user:"+user.ID, map[string]interface{}{
			"username": user.Username,
			"from":     current,
			"to":       target,
			"groups":   groups,
		})
	}
	if desired != "" && target == desired && (target != current || owned) {
		return desired, nil
	}
	return "", nil
}

// idpMappingInput is what a client may set on a mapping.
type idpMappingInput struct {
	Group        string           `json:"group"`
	Role         string           `json:"role"`
	Grant        *common.IdPGrant `json:"grant"`
	AccessRoleID string           `json:"access_role_id"`
}

func (s *APIServer) validateIdPMapping(c *gin.Context, m *common.IdPGroupMapping) error {
	if err := m.Validate(validateGrantTargets); err != nil {
		return apperr.Invalidf(err.Error())
	}
	if m.Grant != nil && m.Grant.MachineID != "" {
		if _, err := s.store.GetMachine(c.Request.Context(), m.Grant.MachineID); err != nil {
			if errors.Is(err, database.ErrNotFound) {
				return apperr.Invalidf(fmt.Sprintf("grant: machine %q not found", m.Grant.MachineID))
			}
			return fmt.Errorf("look up machine: %w", err)
		}
	}
	if m.AccessRoleID != "" {
		if _, err := s.store.GetAccessRole(c.Request.Context(), m.AccessRoleID); err != nil {
			if errors.Is(err, database.ErrNotFound) {
				return apperr.Invalidf(fmt.Sprintf("access role %q not found", m.AccessRoleID))
			}
			return fmt.Errorf("look up access role: %w", err)
		}
	}
	return nil
}

// requireAdminForIdP refuses mapping changes from anyone but an admin: a
// mapping can give the admin role.
func requireAdminForIdP(c *gin.Context) bool {
	if callerIsAdmin(c) {
		return true
	}
	c.JSON(http.StatusForbidden, gin.H{"error": "only admins can change identity provider group mappings"})
	return false
}

// listIdPGroupMappings is GET /admin/idp-group-mappings.
func (s *APIServer) listIdPGroupMappings(c *gin.Context) {
	mappings, err := s.store.ListIdPGroupMappings(c.Request.Context())
	if err != nil {
		s.fail(c, fmt.Errorf("list idp mappings: %w", err))
		return
	}
	c.JSON(http.StatusOK, mappings)
}

// applyIdPMappings re-syncs every provider user after a mapping change and
// answers with the mapping. The change is stored even when applying it to
// some users fails; the error says so and the next sign-in retries.
func (s *APIServer) applyIdPMappings(c *gin.Context, status int, m *common.IdPGroupMapping, mappings []*common.IdPGroupMapping, action string) {
	n, err := s.resyncIdPUsers(c, mappings, map[string]interface{}{"trigger": action, "mapping_id": m.ID})
	if err != nil {
		s.logger.Error("Applying IdP group mapping %s: %v", m.ID, err)
		c.JSON(http.StatusInternalServerError, gin.H{
			"error":        "the mapping change is saved but could not be applied to every user; it is retried at each user's next sign-in",
			"synced_users": n,
		})
		return
	}
	c.JSON(status, m)
}

// createIdPGroupMapping is POST /admin/idp-group-mappings.
func (s *APIServer) createIdPGroupMapping(c *gin.Context) {
	if !requireAdminForIdP(c) {
		return
	}
	var in idpMappingInput
	if err := c.ShouldBindJSON(&in); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	m := &common.IdPGroupMapping{Group: in.Group, Role: in.Role, Grant: in.Grant, AccessRoleID: in.AccessRoleID, CreatedBy: c.GetString("user_id")}
	if err := s.validateIdPMapping(c, m); err != nil {
		s.fail(c, err)
		return
	}
	ctx := c.Request.Context()
	if err := s.store.CreateIdPGroupMapping(ctx, m); err != nil {
		s.fail(c, err)
		return
	}
	s.recordAudit(c, "idp.mapping.create", "idp_mapping:"+m.ID, idpMappingAudit(m))
	mappings, err := s.store.ListIdPGroupMappings(ctx)
	if err != nil {
		s.fail(c, err)
		return
	}
	s.applyIdPMappings(c, http.StatusCreated, m, mappings, "idp.mapping.create")
}

// updateIdPGroupMapping is PUT /admin/idp-group-mappings/:id.
func (s *APIServer) updateIdPGroupMapping(c *gin.Context) {
	if !requireAdminForIdP(c) {
		return
	}
	var in idpMappingInput
	if err := c.ShouldBindJSON(&in); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	ctx := c.Request.Context()
	m, err := s.store.GetIdPGroupMapping(ctx, c.Param("id"))
	if err != nil {
		s.fail(c, err)
		return
	}
	before := idpMappingAudit(m)
	m.Group, m.Role, m.Grant, m.AccessRoleID = in.Group, in.Role, in.Grant, in.AccessRoleID
	if err := s.validateIdPMapping(c, m); err != nil {
		s.fail(c, err)
		return
	}
	if err := s.store.UpdateIdPGroupMapping(ctx, m); err != nil {
		s.fail(c, err)
		return
	}
	meta := idpMappingAudit(m)
	meta["before"] = before
	s.recordAudit(c, "idp.mapping.update", "idp_mapping:"+m.ID, meta)
	mappings, err := s.store.ListIdPGroupMappings(ctx)
	if err != nil {
		s.fail(c, err)
		return
	}
	s.applyIdPMappings(c, http.StatusOK, m, mappings, "idp.mapping.update")
}

// deleteIdPGroupMapping is DELETE /admin/idp-group-mappings/:id. The access
// the mapping gave is taken away first, so its grants are never left
// without a link explaining them.
func (s *APIServer) deleteIdPGroupMapping(c *gin.Context) {
	if !requireAdminForIdP(c) {
		return
	}
	ctx := c.Request.Context()
	m, err := s.store.GetIdPGroupMapping(ctx, c.Param("id"))
	if err != nil {
		s.fail(c, err)
		return
	}
	all, err := s.store.ListIdPGroupMappings(ctx)
	if err != nil {
		s.fail(c, err)
		return
	}
	rest := slices.DeleteFunc(all, func(x *common.IdPGroupMapping) bool { return x.ID == m.ID })
	if _, err := s.resyncIdPUsers(c, rest, map[string]interface{}{"trigger": "idp.mapping.delete", "mapping_id": m.ID}); err != nil {
		s.logger.Error("Removing access given by IdP group mapping %s: %v", m.ID, err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "the access this mapping gave could not be removed from every user; the mapping is kept, retry the delete"})
		return
	}
	if err := s.store.DeleteIdPGroupMapping(ctx, m.ID); err != nil {
		s.fail(c, err)
		return
	}
	s.recordAudit(c, "idp.mapping.delete", "idp_mapping:"+m.ID, idpMappingAudit(m))
	c.Status(http.StatusNoContent)
}

func idpMappingAudit(m *common.IdPGroupMapping) map[string]interface{} {
	meta := map[string]interface{}{"group": m.Group, "role": m.Role}
	if m.AccessRoleID != "" {
		meta["access_role_id"] = m.AccessRoleID
	}
	if g := m.Grant; g != nil {
		meta["grant"] = map[string]interface{}{
			"machine_id":   g.MachineID,
			"machine_tags": g.MachineTags,
			"access_type":  g.AccessType,
			"remote_users": g.RemoteUsers,
		}
	}
	return meta
}
