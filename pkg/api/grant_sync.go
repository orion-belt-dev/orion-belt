package api

import (
	"context"
	"errors"
	"slices"

	"github.com/orion-belt-dev/orion-belt/pkg/common"
)

// grantKey identifies the one grant a sync keeps per machine and access
// type.
type grantKey struct{ machineID, accessType string }

// wantedGrant is what the sources (IdP mappings or access roles) ask for on
// one grantKey.
type wantedGrant struct {
	remoteUsers []string
	sourceIDs   []string
}

// want adds what one source asks for to wanted.
func want(wanted map[grantKey]*wantedGrant, k grantKey, remoteUsers []string, sourceID string) {
	w := wanted[k]
	if w == nil {
		w = &wantedGrant{remoteUsers: []string{}}
		wanted[k] = w
	}
	for _, u := range remoteUsers {
		if !slices.Contains(w.remoteUsers, u) {
			w.remoteUsers = append(w.remoteUsers, u)
		}
	}
	if !slices.Contains(w.sourceIDs, sourceID) {
		w.sourceIDs = append(w.sourceIDs, sourceID)
	}
}

// linkedGrant is one link between a grant a sync manages and a source that
// justifies it.
type linkedGrant struct {
	permissionID, sourceID, machineID, accessType string
	remoteUsers                                   []string
}

// grantLinker is how a sync records which sources justify a grant, and how
// it names them in the audit log.
type grantLinker struct {
	link        func(ctx context.Context, permissionID, sourceID string) error
	unlink      func(ctx context.Context, permissionID, sourceID string) error
	auditPrefix string                 // "idp.grant" or "access_role.grant"
	sourcesKey  string                 // metadata key listing the sources
	extra       map[string]interface{} // added to every audit entry
}

type auditFunc func(action, resource string, meta map[string]interface{})

// reconcileGrants makes userID's linked grants match wanted: grants no
// longer wanted are revoked, missing ones created and linked, and remote
// users brought in line. A grant made by hand, or by another sync, is left
// as it is and not taken over. It returns how many grants were revoked.
func (s *APIServer) reconcileGrants(ctx context.Context, audit auditFunc, userID string, wanted map[grantKey]*wantedGrant, links []linkedGrant, gl grantLinker) (int, error) {
	meta := func(m map[string]interface{}) map[string]interface{} {
		for k, v := range gl.extra {
			m[k] = v
		}
		return m
	}
	// The grant kept for each key, and the sources linked to each grant.
	kept := map[grantKey]*linkedGrant{}
	linked := map[string][]string{}
	var grants []*linkedGrant
	for i := range links {
		l := &links[i]
		if _, seen := linked[l.permissionID]; !seen {
			grants = append(grants, l)
		}
		linked[l.permissionID] = append(linked[l.permissionID], l.sourceID)
	}
	var errs []error
	revoked := 0
	for _, g := range grants {
		k := grantKey{g.machineID, g.accessType}
		w, wantIt := wanted[k]
		if wantIt && kept[k] == nil {
			kept[k] = g
			for _, sid := range linked[g.permissionID] {
				if !slices.Contains(w.sourceIDs, sid) {
					if err := gl.unlink(ctx, g.permissionID, sid); err != nil {
						errs = append(errs, err)
					}
				}
			}
			continue
		}
		if err := s.authService.RevokePermission(ctx, g.permissionID); err != nil {
			errs = append(errs, err)
			continue
		}
		revoked++
		audit(gl.auditPrefix+".revoke", "machine:"+g.machineID, meta(map[string]interface{}{
			"user_id":     userID,
			"access_type": g.accessType,
			gl.sourcesKey: linked[g.permissionID],
		}))
		s.kubeGrantChanged(g.machineID, g.accessType)
	}

	for k, w := range wanted {
		if g := kept[k]; g != nil {
			if !sameSet(g.remoteUsers, w.remoteUsers) {
				if err := s.updateLinkedRemoteUsers(ctx, audit, userID, g, w.remoteUsers, gl, meta); err != nil {
					errs = append(errs, err)
				}
			}
			for _, sid := range w.sourceIDs {
				if !slices.Contains(linked[g.permissionID], sid) {
					if err := gl.link(ctx, g.permissionID, sid); err != nil {
						errs = append(errs, err)
					}
				}
			}
			continue
		}
		if existing, err := s.store.FindActivePermission(ctx, userID, k.machineID, k.accessType); err == nil && existing != nil {
			continue
		}
		perm := common.NewPermission(userID, k.machineID, k.accessType, w.remoteUsers, "", nil)
		if err := s.authService.CreateGrant(ctx, perm); err != nil {
			errs = append(errs, err)
			continue
		}
		for _, sid := range w.sourceIDs {
			if err := gl.link(ctx, perm.ID, sid); err != nil {
				errs = append(errs, err)
			}
		}
		audit(gl.auditPrefix+".add", "machine:"+k.machineID, meta(map[string]interface{}{
			"user_id":      userID,
			"access_type":  k.accessType,
			"remote_users": w.remoteUsers,
			gl.sourcesKey:  w.sourceIDs,
		}))
		s.kubeGrantChanged(k.machineID, k.accessType)
	}
	return revoked, errors.Join(errs...)
}

func (s *APIServer) updateLinkedRemoteUsers(ctx context.Context, audit auditFunc, userID string, g *linkedGrant, users []string, gl grantLinker, meta func(map[string]interface{}) map[string]interface{}) error {
	perm, err := s.store.GetPermission(ctx, g.permissionID)
	if err != nil {
		return err
	}
	perm.RemoteUsers = users
	if err := s.store.UpdatePermission(ctx, perm); err != nil {
		return err
	}
	audit(gl.auditPrefix+".update", "machine:"+g.machineID, meta(map[string]interface{}{
		"user_id":      userID,
		"access_type":  g.accessType,
		"remote_users": users,
	}))
	s.kubeGrantChanged(g.machineID, g.accessType)
	return nil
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

// allMachines lists every machine, a page at a time.
func (s *APIServer) allMachines(ctx context.Context) ([]*common.Machine, error) {
	all := []*common.Machine{}
	for offset := 0; ; offset += idpMachinePage {
		page, err := s.store.ListMachines(ctx, idpMachinePage, offset)
		if err != nil {
			return nil, err
		}
		all = append(all, page...)
		if len(page) < idpMachinePage {
			break
		}
	}
	return all, nil
}
