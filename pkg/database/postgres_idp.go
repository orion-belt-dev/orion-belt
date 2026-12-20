package database

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/lib/pq"
	"github.com/orion-belt-dev/orion-belt/pkg/common"
)

// idpMigrations create the tables behind identity-provider group mappings:
// the mappings, which grants each mapping justifies, and the groups each
// user's last provider sign-in listed.
var idpMigrations = []string{
	`CREATE TABLE IF NOT EXISTS idp_group_mappings (
		id VARCHAR(36) PRIMARY KEY,
		idp_group VARCHAR(255) NOT NULL,
		role VARCHAR(50) NOT NULL DEFAULT '',
		grant_spec JSONB,
		created_by VARCHAR(36) REFERENCES users(id) ON DELETE SET NULL,
		created_at TIMESTAMPTZ NOT NULL,
		updated_at TIMESTAMPTZ NOT NULL
	)`,
	`CREATE INDEX IF NOT EXISTS idx_idp_group_mappings_group ON idp_group_mappings(idp_group)`,
	// A grant stays while at least one mapping links to it. Deleting the
	// grant drops its links; a mapping is deleted only after its grants have
	// been revoked or relinked.
	`CREATE TABLE IF NOT EXISTS idp_mapped_grants (
		permission_id VARCHAR(36) NOT NULL REFERENCES permissions(id) ON DELETE CASCADE,
		mapping_id VARCHAR(36) NOT NULL REFERENCES idp_group_mappings(id) ON DELETE CASCADE,
		PRIMARY KEY (permission_id, mapping_id)
	)`,
	`CREATE INDEX IF NOT EXISTS idx_idp_mapped_grants_mapping ON idp_mapped_grants(mapping_id)`,
	`CREATE TABLE IF NOT EXISTS idp_user_sync (
		user_id VARCHAR(36) PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
		groups TEXT[] NOT NULL DEFAULT '{}',
		mapped_role VARCHAR(50) NOT NULL DEFAULT '',
		synced_at TIMESTAMPTZ NOT NULL
	)`,
}

const idpMappingColumns = `id, idp_group, role, grant_spec, COALESCE(access_role_id, ''), COALESCE(created_by, ''), created_at, updated_at`

func scanIdPMapping(row interface{ Scan(...any) error }) (*common.IdPGroupMapping, error) {
	m := &common.IdPGroupMapping{}
	var grant []byte
	if err := row.Scan(&m.ID, &m.Group, &m.Role, &grant, &m.AccessRoleID, &m.CreatedBy, &m.CreatedAt, &m.UpdatedAt); err != nil {
		return nil, err
	}
	if len(grant) > 0 && string(grant) != "null" {
		m.Grant = &common.IdPGrant{}
		if err := json.Unmarshal(grant, m.Grant); err != nil {
			return nil, fmt.Errorf("decode idp mapping %s grant: %w", m.ID, err)
		}
	}
	m.CreatedAt = common.FromDBTimestamp(m.CreatedAt)
	m.UpdatedAt = common.FromDBTimestamp(m.UpdatedAt)
	return m, nil
}

func idpGrantJSON(g *common.IdPGrant) (any, error) {
	if g == nil {
		return nil, nil
	}
	raw, err := json.Marshal(g)
	if err != nil {
		return nil, err
	}
	return raw, nil
}

// ListIdPGroupMappings returns every mapping by group, oldest first.
func (s *PostgresStore) ListIdPGroupMappings(ctx context.Context) ([]*common.IdPGroupMapping, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+idpMappingColumns+` FROM idp_group_mappings ORDER BY idp_group, created_at, id`)
	if err != nil {
		return nil, fmt.Errorf("list idp mappings: %w", err)
	}
	defer rows.Close()
	out := []*common.IdPGroupMapping{}
	for rows.Next() {
		m, err := scanIdPMapping(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// GetIdPGroupMapping returns one mapping, or ErrNotFound.
func (s *PostgresStore) GetIdPGroupMapping(ctx context.Context, id string) (*common.IdPGroupMapping, error) {
	m, err := scanIdPMapping(s.db.QueryRowContext(ctx,
		`SELECT `+idpMappingColumns+` FROM idp_group_mappings WHERE id=$1`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get idp mapping: %w", err)
	}
	return m, nil
}

// CreateIdPGroupMapping stores m, setting its ID and timestamps.
func (s *PostgresStore) CreateIdPGroupMapping(ctx context.Context, m *common.IdPGroupMapping) error {
	grant, err := idpGrantJSON(m.Grant)
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	m.ID = uuid.New().String()
	m.CreatedAt, m.UpdatedAt = now, now
	_, err = s.db.ExecContext(ctx, `INSERT INTO idp_group_mappings
		(id, idp_group, role, grant_spec, access_role_id, created_by, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $7)`,
		m.ID, m.Group, m.Role, grant, nullableString(m.AccessRoleID), nullableString(m.CreatedBy), now)
	if err != nil {
		return fmt.Errorf("create idp mapping: %w", err)
	}
	return nil
}

// UpdateIdPGroupMapping replaces the group, role and grant of m.
func (s *PostgresStore) UpdateIdPGroupMapping(ctx context.Context, m *common.IdPGroupMapping) error {
	grant, err := idpGrantJSON(m.Grant)
	if err != nil {
		return err
	}
	m.UpdatedAt = time.Now().UTC()
	res, err := s.db.ExecContext(ctx, `UPDATE idp_group_mappings
		SET idp_group=$2, role=$3, grant_spec=$4, access_role_id=$5, updated_at=$6 WHERE id=$1`,
		m.ID, m.Group, m.Role, grant, nullableString(m.AccessRoleID), m.UpdatedAt)
	if err != nil {
		return fmt.Errorf("update idp mapping: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// DeleteIdPGroupMapping deletes a mapping and its links. Revoke the grants
// it justified first: once the links are gone nothing ties them to it.
func (s *PostgresStore) DeleteIdPGroupMapping(ctx context.Context, id string) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM idp_group_mappings WHERE id=$1`, id)
	if err != nil {
		return fmt.Errorf("delete idp mapping: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// ListIdPMappedGrants returns the links on userID's grants, expired grants
// included, so a sync can clean those up too.
func (s *PostgresStore) ListIdPMappedGrants(ctx context.Context, userID string) ([]*common.IdPMappedGrant, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT l.permission_id, l.mapping_id, p.user_id, p.machine_id, p.access_type, p.remote_users
		FROM idp_mapped_grants l JOIN permissions p ON p.id = l.permission_id
		WHERE p.user_id = $1 ORDER BY p.machine_id, p.access_type, l.mapping_id`, userID)
	if err != nil {
		return nil, fmt.Errorf("list idp mapped grants: %w", err)
	}
	defer rows.Close()
	out := []*common.IdPMappedGrant{}
	for rows.Next() {
		g := &common.IdPMappedGrant{}
		var users pq.StringArray
		if err := rows.Scan(&g.PermissionID, &g.MappingID, &g.UserID, &g.MachineID, &g.AccessType, &users); err != nil {
			return nil, err
		}
		g.RemoteUsers = []string(users)
		out = append(out, g)
	}
	return out, rows.Err()
}

// LinkIdPMappedGrant records that mappingID justifies the grant. Linking
// twice is a no-op.
func (s *PostgresStore) LinkIdPMappedGrant(ctx context.Context, permissionID, mappingID string) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO idp_mapped_grants (permission_id, mapping_id)
		VALUES ($1, $2) ON CONFLICT DO NOTHING`, permissionID, mappingID)
	if err != nil {
		return fmt.Errorf("link idp mapped grant: %w", err)
	}
	return nil
}

// UnlinkIdPMappedGrant removes one link, leaving the grant in place.
func (s *PostgresStore) UnlinkIdPMappedGrant(ctx context.Context, permissionID, mappingID string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM idp_mapped_grants WHERE permission_id=$1 AND mapping_id=$2`,
		permissionID, mappingID)
	if err != nil {
		return fmt.Errorf("unlink idp mapped grant: %w", err)
	}
	return nil
}

// GetIdPUserSync returns what userID's last provider sign-in recorded, or
// ErrNotFound when they have never signed in through it.
func (s *PostgresStore) GetIdPUserSync(ctx context.Context, userID string) (*common.IdPUserSync, error) {
	out := &common.IdPUserSync{}
	var groups pq.StringArray
	err := s.db.QueryRowContext(ctx,
		`SELECT user_id, groups, mapped_role, synced_at FROM idp_user_sync WHERE user_id=$1`, userID).
		Scan(&out.UserID, &groups, &out.MappedRole, &out.SyncedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get idp user sync: %w", err)
	}
	out.Groups = []string(groups)
	out.SyncedAt = common.FromDBTimestamp(out.SyncedAt)
	return out, nil
}

// PutIdPUserSync creates or replaces a user's sync record.
func (s *PostgresStore) PutIdPUserSync(ctx context.Context, sync *common.IdPUserSync) error {
	groups := sync.Groups
	if groups == nil {
		groups = []string{}
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO idp_user_sync (user_id, groups, mapped_role, synced_at)
		VALUES ($1, $2, $3, $4)
		ON CONFLICT (user_id) DO UPDATE SET groups=EXCLUDED.groups, mapped_role=EXCLUDED.mapped_role,
			synced_at=EXCLUDED.synced_at`,
		sync.UserID, pq.Array(groups), sync.MappedRole, sync.SyncedAt)
	if err != nil {
		return fmt.Errorf("put idp user sync: %w", err)
	}
	return nil
}

// ListIdPUserSyncs returns every user who has signed in through the
// provider.
func (s *PostgresStore) ListIdPUserSyncs(ctx context.Context) ([]*common.IdPUserSync, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT user_id, groups, mapped_role, synced_at FROM idp_user_sync ORDER BY user_id`)
	if err != nil {
		return nil, fmt.Errorf("list idp user syncs: %w", err)
	}
	defer rows.Close()
	out := []*common.IdPUserSync{}
	for rows.Next() {
		u := &common.IdPUserSync{}
		var groups pq.StringArray
		if err := rows.Scan(&u.UserID, &groups, &u.MappedRole, &u.SyncedAt); err != nil {
			return nil, err
		}
		u.Groups = []string(groups)
		u.SyncedAt = common.FromDBTimestamp(u.SyncedAt)
		out = append(out, u)
	}
	return out, rows.Err()
}
