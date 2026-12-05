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

// grantKey identifies the one grant a sync keeps per machine and access
// type.
type grantKey struct{ machineID, accessType string }

// wantedGrant is what the matching mappings ask for on one grantKey.
type wantedGrant struct {
	remoteUsers []string
	mappingIDs  []string
}

// idpSync applies mappings to one user. actor is who the audit entries are
// attributed to: the user on sign-in, the admin on a mapping change.
type idpSync struct {
	s        *APIServer
	c        *gin.Context
	actor    string
	trigger  map[string]interface{}
	machines []*common.Machine
}

// syncIdPUser brings user's mapped role and grants in line with groups and
// records the groups for later mapping changes.
func (s *APIServer) syncIdPUser(c *gin.Context, actor string, user *common.User, groups []string, mappings []*common.IdPGroupMapping, trigger map[string]interface{}) error {
	s.idpMu.Lock()
	defer s.idpMu.Unlock()
	sy := &idpSync{s: s, c: c, actor: actor, trigger: trigger}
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
	sy := &idpSync{s: s, c: c, actor: c.GetString("user_id"), trigger: trigger}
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
	all := []*common.Machine{}
	for offset := 0; ; offset += idpMachinePage {
		page, err := sy.s.store.ListMachines(ctx, idpMachinePage, offset)
		if err != nil {
			return nil, err
		}
		all = append(all, page...)
		if len(page) < idpMachinePage {
			break
		}
	}
	sy.machines = all
	return all, nil
}

func (sy *idpSync) audit(action, resource string, meta map[string]interface{}) {
	for k, v := range sy.trigger {
		meta[k] = v
	}
	sy.s.recordAuditAs(sy.c, sy.actor, action, resource, meta)
}

func (sy *idpSync) user(user *common.User, groups []string, mappings []*common.IdPGroupMapping) error {
	ctx := sy.c.Request.Context()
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
			if !m.Grant.Matches(machine) {
				continue
			}
			k := grantKey{machine.ID, m.Grant.AccessType}
			w := wanted[k]
			if w == nil {
				w = &wantedGrant{remoteUsers: []string{}}
				wanted[k] = w
			}
			for _, u := range m.Grant.RemoteUsers {
				if !slices.Contains(w.remoteUsers, u) {
					w.remoteUsers = append(w.remoteUsers, u)
				}
			}
			w.mappingIDs = append(w.mappingIDs, m.ID)
		}
	}

	links, err := s.store.ListIdPMappedGrants(ctx, user.ID)
	if err != nil {
		return err
	}
	// The grant kept for each key, and the mappings linked to each grant.
	kept := map[grantKey]*common.IdPMappedGrant{}
	linked := map[string][]string{}
	var grants []*common.IdPMappedGrant
	for _, l := range links {
		if _, seen := linked[l.PermissionID]; !seen {
			grants = append(grants, l)
		}
		linked[l.PermissionID] = append(linked[l.PermissionID], l.MappingID)
	}
	var errs []error
	for _, g := range grants {
		k := grantKey{g.MachineID, g.AccessType}
		w, want := wanted[k]
		if want && kept[k] == nil {
			kept[k] = g
			for _, mid := range linked[g.PermissionID] {
				if !slices.Contains(w.mappingIDs, mid) {
					if err := s.store.UnlinkIdPMappedGrant(ctx, g.PermissionID, mid); err != nil {
						errs = append(errs, err)
					}
				}
			}
			continue
		}
		if err := s.authService.RevokePermission(ctx, g.PermissionID); err != nil {
			errs = append(errs, err)
			continue
		}
		sy.audit("idp.grant.revoke", "machine:"+g.MachineID, map[string]interface{}{
			"user_id":     user.ID,
			"access_type": g.AccessType,
			"mappings":    linked[g.PermissionID],
			"groups":      groups,
		})
		s.kubeGrantChanged(g.MachineID, g.AccessType)
	}

	for k, w := range wanted {
		if g := kept[k]; g != nil {
			if !sameSet(g.RemoteUsers, w.remoteUsers) {
				if err := sy.updateRemoteUsers(ctx, g, w.remoteUsers); err != nil {
					errs = append(errs, err)
				}
			}
			for _, mid := range w.mappingIDs {
				if !slices.Contains(linked[g.PermissionID], mid) {
					if err := s.store.LinkIdPMappedGrant(ctx, g.PermissionID, mid); err != nil {
						errs = append(errs, err)
					}
				}
			}
			continue
		}
		// A grant made by hand is left as it is and not taken over: it
		// outlives the group membership.
		if existing, err := s.store.FindActivePermission(ctx, user.ID, k.machineID, k.accessType); err == nil && existing != nil {
			continue
		}
		perm := common.NewPermission(user.ID, k.machineID, k.accessType, w.remoteUsers, "", nil)
		if err := s.authService.CreateGrant(ctx, perm); err != nil {
			errs = append(errs, err)
			continue
		}
		for _, mid := range w.mappingIDs {
			if err := s.store.LinkIdPMappedGrant(ctx, perm.ID, mid); err != nil {
				errs = append(errs, err)
			}
		}
		sy.audit("idp.grant.add", "machine:"+k.machineID, map[string]interface{}{
			"user_id":      user.ID,
			"access_type":  k.accessType,
			"remote_users": w.remoteUsers,
			"mappings":     w.mappingIDs,
			"groups":       groups,
		})
		s.kubeGrantChanged(k.machineID, k.accessType)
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
	return errors.Join(errs...)
}

func (sy *idpSync) updateRemoteUsers(ctx context.Context, g *common.IdPMappedGrant, users []string) error {
	perm, err := sy.s.store.GetPermission(ctx, g.PermissionID)
	if err != nil {
		return err
	}
	perm.RemoteUsers = users
	if err := sy.s.store.UpdatePermission(ctx, perm); err != nil {
		return err
	}
	sy.audit("idp.grant.update", "machine:"+g.MachineID, map[string]interface{}{
		"user_id":      g.UserID,
		"access_type":  g.AccessType,
		"remote_users": users,
	})
	sy.s.kubeGrantChanged(g.MachineID, g.AccessType)
	return nil
}

// role applies the highest role the matching mappings give. A mapping only
// raises a role; it lowers one only when an earlier sync gave it and no
// admin has changed it since. It returns the role the sync now owns, or "".
func (sy *idpSync) role(user *common.User, groups []string, matched []*common.IdPGroupMapping) (string, error) {
	ctx := sy.c.Request.Context()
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

func sameSet(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for _, v := range a {
		if !slices.Contains(b, v) {
			return false
		}
	}
	return true
}

// idpMappingInput is what a client may set on a mapping.
type idpMappingInput struct {
	Group string           `json:"group"`
	Role  string           `json:"role"`
	Grant *common.IdPGrant `json:"grant"`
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
	m := &common.IdPGroupMapping{Group: in.Group, Role: in.Role, Grant: in.Grant, CreatedBy: c.GetString("user_id")}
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
	m.Group, m.Role, m.Grant = in.Group, in.Role, in.Grant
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
