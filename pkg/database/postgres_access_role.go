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

// accessRoleMigrations create access roles, who holds each one and which
// grants each role justifies. They run after idpMigrations: a group mapping
// can give an access role.
var accessRoleMigrations = []string{
	`CREATE TABLE IF NOT EXISTS access_roles (
		id VARCHAR(36) PRIMARY KEY,
		name VARCHAR(100) UNIQUE NOT NULL,
		description TEXT NOT NULL DEFAULT '',
		grants JSONB NOT NULL,
		created_by VARCHAR(36) REFERENCES users(id) ON DELETE SET NULL,
		created_at TIMESTAMPTZ NOT NULL,
		updated_at TIMESTAMPTZ NOT NULL
	)`,
	`CREATE TABLE IF NOT EXISTS access_role_members (
		role_id VARCHAR(36) NOT NULL REFERENCES access_roles(id) ON DELETE CASCADE,
		user_id VARCHAR(36) NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		source VARCHAR(10) NOT NULL,
		assigned_by VARCHAR(36) REFERENCES users(id) ON DELETE SET NULL,
		assigned_at TIMESTAMPTZ NOT NULL,
		PRIMARY KEY (role_id, user_id, source)
	)`,
	`CREATE INDEX IF NOT EXISTS idx_access_role_members_user ON access_role_members(user_id)`,
	// As with idp_mapped_grants, a grant stays while a role links to it; a
	// role is deleted only after its grants have been revoked.
	`CREATE TABLE IF NOT EXISTS access_role_grants (
		permission_id VARCHAR(36) NOT NULL REFERENCES permissions(id) ON DELETE CASCADE,
		role_id VARCHAR(36) NOT NULL REFERENCES access_roles(id) ON DELETE CASCADE,
		PRIMARY KEY (permission_id, role_id)
	)`,
	`CREATE INDEX IF NOT EXISTS idx_access_role_grants_role ON access_role_grants(role_id)`,
	// A role in use by a group mapping cannot be deleted.
	`ALTER TABLE idp_group_mappings ADD COLUMN IF NOT EXISTS access_role_id VARCHAR(36) REFERENCES access_roles(id)`,
}

const accessRoleColumns = `id, name, description, grants, COALESCE(created_by, ''), created_at, updated_at`

func scanAccessRole(row interface{ Scan(...any) error }) (*common.AccessRole, error) {
	r := &common.AccessRole{}
	var grants []byte
	if err := row.Scan(&r.ID, &r.Name, &r.Description, &grants, &r.CreatedBy, &r.CreatedAt, &r.UpdatedAt); err != nil {
		return nil, err
	}
	if err := json.Unmarshal(grants, &r.Grants); err != nil {
		return nil, fmt.Errorf("decode access role %s grants: %w", r.ID, err)
	}
	if r.Grants == nil {
		r.Grants = []common.IdPGrant{}
	}
	r.CreatedAt = common.FromDBTimestamp(r.CreatedAt)
	r.UpdatedAt = common.FromDBTimestamp(r.UpdatedAt)
	return r, nil
}

func isForeignKeyViolation(err error) bool {
	var pqErr *pq.Error
	return errors.As(err, &pqErr) && pqErr.Code == "23503"
}

func accessRoleGrantsJSON(grants []common.IdPGrant) []byte {
	if grants == nil {
		grants = []common.IdPGrant{}
	}
	// Strings, string slices and string maps: json.Marshal cannot fail.
	raw, _ := json.Marshal(grants)
	return raw
}

// ListAccessRoles returns every access role by name, with its members.
func (s *PostgresStore) ListAccessRoles(ctx context.Context) ([]*common.AccessRole, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+accessRoleColumns+` FROM access_roles ORDER BY name`)
	if err != nil {
		return nil, fmt.Errorf("list access roles: %w", err)
	}
	defer rows.Close()
	out := []*common.AccessRole{}
	byID := map[string]*common.AccessRole{}
	for rows.Next() {
		r, err := scanAccessRole(rows)
		if err != nil {
			return nil, err
		}
		r.Members = []*common.AccessRoleMember{}
		byID[r.ID] = r
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	members, err := s.queryAccessRoleMembers(ctx, `ORDER BY role_id, assigned_at, user_id`)
	if err != nil {
		return nil, err
	}
	for _, m := range members {
		if r := byID[m.RoleID]; r != nil {
			r.Members = append(r.Members, m)
		}
	}
	return out, nil
}

// GetAccessRole returns one role with its members, or ErrNotFound.
func (s *PostgresStore) GetAccessRole(ctx context.Context, id string) (*common.AccessRole, error) {
	r, err := scanAccessRole(s.db.QueryRowContext(ctx, `SELECT `+accessRoleColumns+` FROM access_roles WHERE id=$1`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get access role: %w", err)
	}
	r.Members, err = s.queryAccessRoleMembers(ctx, `WHERE role_id=$1 ORDER BY assigned_at, user_id`, id)
	if err != nil {
		return nil, err
	}
	return r, nil
}

// CreateAccessRole stores r, setting its ID and timestamps. A duplicate
// name is ErrDuplicate.
func (s *PostgresStore) CreateAccessRole(ctx context.Context, r *common.AccessRole) error {
	now := time.Now().UTC()
	r.ID = uuid.New().String()
	r.CreatedAt, r.UpdatedAt = now, now
	_, err := s.db.ExecContext(ctx, `INSERT INTO access_roles
		(id, name, description, grants, created_by, created_at, updated_at) VALUES ($1, $2, $3, $4, $5, $6, $6)`,
		r.ID, r.Name, r.Description, accessRoleGrantsJSON(r.Grants), nullableString(r.CreatedBy), now)
	if isUniqueViolation(err) {
		return ErrAlreadyExists
	}
	if err != nil {
		return fmt.Errorf("create access role: %w", err)
	}
	return nil
}

// UpdateAccessRole replaces the name, description and grants of r.
func (s *PostgresStore) UpdateAccessRole(ctx context.Context, r *common.AccessRole) error {
	r.UpdatedAt = time.Now().UTC()
	res, err := s.db.ExecContext(ctx, `UPDATE access_roles SET name=$2, description=$3, grants=$4, updated_at=$5 WHERE id=$1`,
		r.ID, r.Name, r.Description, accessRoleGrantsJSON(r.Grants), r.UpdatedAt)
	if isUniqueViolation(err) {
		return ErrAlreadyExists
	}
	if err != nil {
		return fmt.Errorf("update access role: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// DeleteAccessRole deletes a role with its members and links. Revoke the
// grants it justified first.
func (s *PostgresStore) DeleteAccessRole(ctx context.Context, id string) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM access_roles WHERE id=$1`, id)
	if err != nil {
		return fmt.Errorf("delete access role: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *PostgresStore) queryAccessRoleMembers(ctx context.Context, where string, args ...any) ([]*common.AccessRoleMember, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT role_id, user_id, source, COALESCE(assigned_by, ''), assigned_at
		FROM access_role_members `+where, args...)
	if err != nil {
		return nil, fmt.Errorf("list access role members: %w", err)
	}
	defer rows.Close()
	out := []*common.AccessRoleMember{}
	for rows.Next() {
		m := &common.AccessRoleMember{}
		if err := rows.Scan(&m.RoleID, &m.UserID, &m.Source, &m.AssignedBy, &m.AssignedAt); err != nil {
			return nil, err
		}
		m.AssignedAt = common.FromDBTimestamp(m.AssignedAt)
		out = append(out, m)
	}
	return out, rows.Err()
}

// ListUserAccessRoleMembers returns every role assignment of userID.
func (s *PostgresStore) ListUserAccessRoleMembers(ctx context.Context, userID string) ([]*common.AccessRoleMember, error) {
	return s.queryAccessRoleMembers(ctx, `WHERE user_id=$1 ORDER BY role_id, source`, userID)
}

// ListAccessRoleUserIDs returns every user holding at least one access role.
func (s *PostgresStore) ListAccessRoleUserIDs(ctx context.Context) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT DISTINCT user_id FROM access_role_members ORDER BY user_id`)
	if err != nil {
		return nil, fmt.Errorf("list access role holders: %w", err)
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// AddAccessRoleMember assigns roleID to userID from source. Assigning twice
// is a no-op.
func (s *PostgresStore) AddAccessRoleMember(ctx context.Context, m *common.AccessRoleMember) error {
	if m.AssignedAt.IsZero() {
		m.AssignedAt = time.Now().UTC()
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO access_role_members (role_id, user_id, source, assigned_by, assigned_at)
		VALUES ($1, $2, $3, $4, $5) ON CONFLICT DO NOTHING`,
		m.RoleID, m.UserID, m.Source, nullableString(m.AssignedBy), m.AssignedAt)
	if isForeignKeyViolation(err) {
		return ErrNotFound
	}
	if err != nil {
		return fmt.Errorf("add access role member: %w", err)
	}
	return nil
}

// RemoveAccessRoleMember removes one assignment; removing a missing one is
// ErrNotFound.
func (s *PostgresStore) RemoveAccessRoleMember(ctx context.Context, roleID, userID, source string) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM access_role_members WHERE role_id=$1 AND user_id=$2 AND source=$3`,
		roleID, userID, source)
	if err != nil {
		return fmt.Errorf("remove access role member: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// ListAccessRoleGrants returns the links on userID's grants, expired grants
// included, so a sync can clean those up too.
func (s *PostgresStore) ListAccessRoleGrants(ctx context.Context, userID string) ([]*common.AccessRoleGrant, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT l.permission_id, l.role_id, p.user_id, p.machine_id, p.access_type, p.remote_users
		FROM access_role_grants l JOIN permissions p ON p.id = l.permission_id
		WHERE p.user_id = $1 ORDER BY p.machine_id, p.access_type, l.role_id`, userID)
	if err != nil {
		return nil, fmt.Errorf("list access role grants: %w", err)
	}
	defer rows.Close()
	out := []*common.AccessRoleGrant{}
	for rows.Next() {
		g := &common.AccessRoleGrant{}
		var users pq.StringArray
		if err := rows.Scan(&g.PermissionID, &g.RoleID, &g.UserID, &g.MachineID, &g.AccessType, &users); err != nil {
			return nil, err
		}
		g.RemoteUsers = []string(users)
		out = append(out, g)
	}
	return out, rows.Err()
}

// LinkAccessRoleGrant records that roleID justifies the grant. Linking twice
// is a no-op.
func (s *PostgresStore) LinkAccessRoleGrant(ctx context.Context, permissionID, roleID string) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO access_role_grants (permission_id, role_id) VALUES ($1, $2)
		ON CONFLICT DO NOTHING`, permissionID, roleID)
	if err != nil {
		return fmt.Errorf("link access role grant: %w", err)
	}
	return nil
}

// UnlinkAccessRoleGrant removes one link, leaving the grant in place.
func (s *PostgresStore) UnlinkAccessRoleGrant(ctx context.Context, permissionID, roleID string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM access_role_grants WHERE permission_id=$1 AND role_id=$2`,
		permissionID, roleID)
	if err != nil {
		return fmt.Errorf("unlink access role grant: %w", err)
	}
	return nil
}
