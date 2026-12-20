package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/orion-belt-dev/orion-belt/pkg/apperr"
	"github.com/orion-belt-dev/orion-belt/pkg/common"
	"github.com/orion-belt-dev/orion-belt/pkg/database"
)

// roleSync applies a user's access roles as linked grants. Its audit
// entries are attributed to actor and carry trigger.
type roleSync struct {
	s        *APIServer
	ctx      context.Context
	ip       string
	actor    string
	trigger  map[string]interface{}
	machines []*common.Machine
	roles    map[string]*common.AccessRole
	// fromIdP is set when an IdP sync started this one, so it does not
	// start an IdP sync in turn.
	fromIdP bool
}

func (rs *roleSync) audit(action, resource string, meta map[string]interface{}) {
	for k, v := range rs.trigger {
		meta[k] = v
	}
	rs.s.recordAuditCtx(rs.ctx, rs.ip, rs.actor, action, resource, meta)
}

func (rs *roleSync) role(id string) (*common.AccessRole, error) {
	if rs.roles == nil {
		all, err := rs.s.store.ListAccessRoles(rs.ctx)
		if err != nil {
			return nil, err
		}
		rs.roles = make(map[string]*common.AccessRole, len(all))
		for _, r := range all {
			rs.roles[r.ID] = r
		}
	}
	return rs.roles[id], nil
}

// user brings userID's role-linked grants in line with the roles they hold.
// When it revokes a grant and the user signs in through the provider, the
// IdP sync runs too, so a mapped grant on the same machine is put back.
func (rs *roleSync) user(userID string) error {
	ctx, s := rs.ctx, rs.s
	members, err := s.store.ListUserAccessRoleMembers(ctx, userID)
	if err != nil {
		return err
	}
	wanted := map[grantKey]*wantedGrant{}
	for _, m := range members {
		role, err := rs.role(m.RoleID)
		if err != nil {
			return err
		}
		if role == nil {
			continue
		}
		for _, g := range role.Grants {
			if rs.machines == nil {
				if rs.machines, err = s.allMachines(ctx); err != nil {
					return fmt.Errorf("list machines: %w", err)
				}
			}
			for _, machine := range rs.machines {
				if g.Matches(machine) {
					want(wanted, grantKey{machine.ID, g.AccessType}, g.RemoteUsers, role.ID)
				}
			}
		}
	}
	links, err := s.store.ListAccessRoleGrants(ctx, userID)
	if err != nil {
		return err
	}
	current := make([]linkedGrant, 0, len(links))
	for _, l := range links {
		current = append(current, linkedGrant{l.PermissionID, l.RoleID, l.MachineID, l.AccessType, l.RemoteUsers})
	}
	revoked, err := s.reconcileGrants(ctx, rs.audit, userID, wanted, current, grantLinker{
		link:        s.store.LinkAccessRoleGrant,
		unlink:      s.store.UnlinkAccessRoleGrant,
		auditPrefix: "access_role.grant",
		sourcesKey:  "roles",
	})
	if revoked == 0 || rs.fromIdP {
		return err
	}
	return errors.Join(err, rs.resyncIdP(userID))
}

func (rs *roleSync) resyncIdP(userID string) error {
	ctx, s := rs.ctx, rs.s
	rec, err := s.store.GetIdPUserSync(ctx, userID)
	if errors.Is(err, database.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	user, err := s.store.GetUser(ctx, userID)
	if err != nil {
		return err
	}
	mappings, err := s.store.ListIdPGroupMappings(ctx)
	if err != nil {
		return err
	}
	sy := &idpSync{s: s, ctx: ctx, ip: rs.ip, actor: rs.actor, trigger: rs.trigger, machines: rs.machines, fromRoles: true}
	return sy.user(user, rec.Groups, mappings)
}

// syncAccessRoleUsers applies access roles to each of userIDs.
func (s *APIServer) syncAccessRoleUsers(ctx context.Context, ip, actor string, userIDs []string, trigger map[string]interface{}) error {
	s.idpMu.Lock()
	defer s.idpMu.Unlock()
	rs := &roleSync{s: s, ctx: ctx, ip: ip, actor: actor, trigger: trigger}
	var errs []error
	for _, id := range userIDs {
		if err := rs.user(id); err != nil {
			errs = append(errs, fmt.Errorf("user %s: %w", id, err))
		}
	}
	return errors.Join(errs...)
}

// syncAccessRoleHolders applies access roles to everyone who holds one, for
// changes that can move machines in or out of a role's tag selectors.
func (s *APIServer) syncAccessRoleHolders(c *gin.Context, trigger map[string]interface{}) {
	ctx := c.Request.Context()
	ids, err := s.store.ListAccessRoleUserIDs(ctx)
	if err == nil {
		err = s.syncAccessRoleUsers(ctx, c.ClientIP(), c.GetString("user_id"), ids, trigger)
	}
	if err != nil {
		s.logger.Error("Applying access roles after %v: %v", trigger["trigger"], err)
	}
}

// grantFromAccessRole reports whether an access role created perm.
func (s *APIServer) grantFromAccessRole(c *gin.Context, perm *common.Permission) bool {
	if perm == nil {
		return false
	}
	links, err := s.store.ListAccessRoleGrants(c.Request.Context(), perm.UserID)
	if err != nil {
		// Treat it as a role grant: the sync is skipped, which leaves the
		// user with less access, never more.
		return true
	}
	for _, l := range links {
		if l.PermissionID == perm.ID {
			return true
		}
	}
	return false
}

// afterGrantRevoked lets a user's access roles cover a machine whose
// hand-made grant was just revoked. A revoked role grant is left revoked
// until the role changes; recreating it would undo the revoke.
func (s *APIServer) afterGrantRevoked(c *gin.Context, perm *common.Permission, fromRole bool) {
	if fromRole {
		return
	}
	if err := s.syncAccessRoleUsers(c.Request.Context(), c.ClientIP(), c.GetString("user_id"), []string{perm.UserID},
		map[string]interface{}{"trigger": "permission.revoke", "permission_id": perm.ID}); err != nil {
		s.logger.Error("Applying access roles after a revoke: %v", err)
	}
}

func memberUserIDs(members []*common.AccessRoleMember) []string {
	seen := map[string]bool{}
	var out []string
	for _, m := range members {
		if !seen[m.UserID] {
			seen[m.UserID] = true
			out = append(out, m.UserID)
		}
	}
	return out
}

// accessRoleInput is what a client may set on an access role.
type accessRoleInput struct {
	Name        string            `json:"name"`
	Description string            `json:"description"`
	Grants      []common.IdPGrant `json:"grants"`
}

func requireAdminForAccessRoles(c *gin.Context) bool {
	if !callerIsAdmin(c) {
		c.JSON(http.StatusForbidden, gin.H{"error": "only admins can change access roles"})
		return false
	}
	return true
}

func (s *APIServer) validateAccessRole(c *gin.Context, r *common.AccessRole) error {
	if err := r.Validate(validateGrantTargets); err != nil {
		return apperr.Invalidf(err.Error())
	}
	for i, g := range r.Grants {
		if g.MachineID == "" {
			continue
		}
		if _, err := s.store.GetMachine(c.Request.Context(), g.MachineID); err != nil {
			if errors.Is(err, database.ErrNotFound) {
				return apperr.Invalidf(fmt.Sprintf("grant %d: machine %q not found", i+1, g.MachineID))
			}
			return fmt.Errorf("look up machine: %w", err)
		}
	}
	return nil
}

func accessRoleAudit(r *common.AccessRole) map[string]interface{} {
	return map[string]interface{}{"name": r.Name, "grants": r.Grants}
}

// listAccessRoles is GET /admin/access-roles.
func (s *APIServer) listAccessRoles(c *gin.Context) {
	roles, err := s.store.ListAccessRoles(c.Request.Context())
	if err != nil {
		s.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, roles)
}

// getAccessRole is GET /admin/access-roles/:id.
func (s *APIServer) getAccessRole(c *gin.Context) {
	r, err := s.store.GetAccessRole(c.Request.Context(), c.Param("id"))
	if err != nil {
		s.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, r)
}

// createAccessRole is POST /admin/access-roles.
func (s *APIServer) createAccessRole(c *gin.Context) {
	if !requireAdminForAccessRoles(c) {
		return
	}
	var in accessRoleInput
	if err := c.ShouldBindJSON(&in); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	r := &common.AccessRole{Name: in.Name, Description: in.Description, Grants: in.Grants, CreatedBy: c.GetString("user_id")}
	if err := s.validateAccessRole(c, r); err != nil {
		s.fail(c, err)
		return
	}
	if err := s.store.CreateAccessRole(c.Request.Context(), r); err != nil {
		s.fail(c, err)
		return
	}
	s.recordAudit(c, "access_role.create", "access_role:"+r.ID, accessRoleAudit(r))
	r.Members = []*common.AccessRoleMember{}
	c.JSON(http.StatusCreated, r)
}

// updateAccessRole is PUT /admin/access-roles/:id. The change is applied at
// once to everyone holding the role; if that fails the role is saved and the
// error returned, as for IdP mappings.
func (s *APIServer) updateAccessRole(c *gin.Context) {
	if !requireAdminForAccessRoles(c) {
		return
	}
	var in accessRoleInput
	if err := c.ShouldBindJSON(&in); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	ctx := c.Request.Context()
	r, err := s.store.GetAccessRole(ctx, c.Param("id"))
	if err != nil {
		s.fail(c, err)
		return
	}
	before := accessRoleAudit(r)
	r.Name, r.Description, r.Grants = in.Name, in.Description, in.Grants
	if err := s.validateAccessRole(c, r); err != nil {
		s.fail(c, err)
		return
	}
	if err := s.store.UpdateAccessRole(ctx, r); err != nil {
		s.fail(c, err)
		return
	}
	s.recordAudit(c, "access_role.update", "access_role:"+r.ID, map[string]interface{}{"before": before, "after": accessRoleAudit(r)})
	if err := s.syncAccessRoleUsers(ctx, c.ClientIP(), c.GetString("user_id"), memberUserIDs(r.Members),
		map[string]interface{}{"trigger": "access_role.update", "role_id": r.ID}); err != nil {
		s.fail(c, fmt.Errorf("role saved, but applying it failed: %w", err))
		return
	}
	c.JSON(http.StatusOK, r)
}

// deleteAccessRole is DELETE /admin/access-roles/:id. The grants the role
// gave are revoked before the role goes; a role a group mapping still
// assigns cannot be deleted.
func (s *APIServer) deleteAccessRole(c *gin.Context) {
	if !requireAdminForAccessRoles(c) {
		return
	}
	ctx := c.Request.Context()
	r, err := s.store.GetAccessRole(ctx, c.Param("id"))
	if err != nil {
		s.fail(c, err)
		return
	}
	mappings, err := s.store.ListIdPGroupMappings(ctx)
	if err != nil {
		s.fail(c, err)
		return
	}
	for _, m := range mappings {
		if m.AccessRoleID == r.ID {
			s.fail(c, apperr.Conflictf(fmt.Sprintf("the single sign-on group %q assigns this role; change that mapping first", m.Group)))
			return
		}
	}
	for _, m := range r.Members {
		if err := s.store.RemoveAccessRoleMember(ctx, r.ID, m.UserID, m.Source); err != nil && !errors.Is(err, database.ErrNotFound) {
			s.fail(c, err)
			return
		}
	}
	if err := s.syncAccessRoleUsers(ctx, c.ClientIP(), c.GetString("user_id"), memberUserIDs(r.Members),
		map[string]interface{}{"trigger": "access_role.delete", "role_id": r.ID}); err != nil {
		s.fail(c, fmt.Errorf("revoking the role's grants: %w", err))
		return
	}
	if err := s.store.DeleteAccessRole(ctx, r.ID); err != nil {
		s.fail(c, err)
		return
	}
	s.recordAudit(c, "access_role.delete", "access_role:"+r.ID, accessRoleAudit(r))
	c.JSON(http.StatusOK, gin.H{"message": "access role deleted"})
}

// addAccessRoleMember is PUT /admin/access-roles/:id/members/:user_id:
// assigns the role to the user directly and applies it.
func (s *APIServer) addAccessRoleMember(c *gin.Context) {
	if !requireAdminForAccessRoles(c) {
		return
	}
	ctx := c.Request.Context()
	r, err := s.store.GetAccessRole(ctx, c.Param("id"))
	if err != nil {
		s.fail(c, err)
		return
	}
	user, err := s.store.GetUser(ctx, c.Param("user_id"))
	if err != nil {
		s.fail(c, err)
		return
	}
	if err := s.store.AddAccessRoleMember(ctx, &common.AccessRoleMember{
		RoleID: r.ID, UserID: user.ID, Source: common.AccessRoleSourceDirect, AssignedBy: c.GetString("user_id"),
	}); err != nil {
		s.fail(c, err)
		return
	}
	s.recordAudit(c, "access_role.member.add", "access_role:"+r.ID, map[string]interface{}{"user_id": user.ID, "username": user.Username})
	if err := s.syncAccessRoleUsers(ctx, c.ClientIP(), c.GetString("user_id"), []string{user.ID},
		map[string]interface{}{"trigger": "access_role.member.add", "role_id": r.ID}); err != nil {
		s.fail(c, fmt.Errorf("role assigned, but applying it failed: %w", err))
		return
	}
	s.respondAccessRole(c, r.ID)
}

// removeAccessRoleMember is DELETE /admin/access-roles/:id/members/:user_id:
// removes a direct assignment. An assignment from a group mapping stays
// until the group changes.
func (s *APIServer) removeAccessRoleMember(c *gin.Context) {
	if !requireAdminForAccessRoles(c) {
		return
	}
	ctx := c.Request.Context()
	roleID, userID := c.Param("id"), c.Param("user_id")
	if err := s.store.RemoveAccessRoleMember(ctx, roleID, userID, common.AccessRoleSourceDirect); err != nil {
		s.fail(c, err)
		return
	}
	s.recordAudit(c, "access_role.member.remove", "access_role:"+roleID, map[string]interface{}{"user_id": userID})
	if err := s.syncAccessRoleUsers(ctx, c.ClientIP(), c.GetString("user_id"), []string{userID},
		map[string]interface{}{"trigger": "access_role.member.remove", "role_id": roleID}); err != nil {
		s.fail(c, fmt.Errorf("assignment removed, but revoking its grants failed: %w", err))
		return
	}
	s.respondAccessRole(c, roleID)
}

func (s *APIServer) respondAccessRole(c *gin.Context, id string) {
	r, err := s.store.GetAccessRole(c.Request.Context(), id)
	if err != nil {
		s.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, r)
}
