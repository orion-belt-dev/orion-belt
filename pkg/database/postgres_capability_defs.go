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
	"github.com/orion-belt-dev/orion-belt/pkg/apperr"
	"github.com/orion-belt-dev/orion-belt/pkg/common"
)

// Errors a capability definition write can end in.
var (
	// ErrCapabilityNameTaken is returned when another live definition has the
	// same name, compared case-insensitively.
	ErrCapabilityNameTaken error = apperr.Conflictf("a capability with this name already exists")
	// ErrCapabilityStale is returned when an edit names a version that is no
	// longer the current one.
	ErrCapabilityStale error = apperr.Conflictf("the capability was changed since it was loaded; reload it and retry")
	// ErrCapabilityArchived is returned when an archived definition is edited.
	ErrCapabilityArchived error = apperr.Conflictf("the capability is archived")
)

// capabilityMigrations create the definitions table, which holds each
// definition's current state, and the versions table, which keeps every
// state it has had. Versions are never updated or deleted.
var capabilityMigrations = []string{
	`CREATE TABLE IF NOT EXISTS capability_definitions (
		id VARCHAR(36) PRIMARY KEY,
		name VARCHAR(128) NOT NULL,
		description TEXT NOT NULL DEFAULT '',
		spec JSONB NOT NULL,
		version INTEGER NOT NULL CHECK (version >= 1),
		archived_at TIMESTAMPTZ,
		created_at TIMESTAMPTZ NOT NULL,
		created_by VARCHAR(36) REFERENCES users(id) ON DELETE SET NULL,
		updated_at TIMESTAMPTZ NOT NULL,
		updated_by VARCHAR(36) REFERENCES users(id) ON DELETE SET NULL
	)`,
	// Names are unique among live definitions only, so an archived name can
	// be reused.
	`CREATE UNIQUE INDEX IF NOT EXISTS idx_capability_definitions_live_name
		ON capability_definitions (lower(name)) WHERE archived_at IS NULL`,
	`CREATE TABLE IF NOT EXISTS capability_versions (
		definition_id VARCHAR(36) NOT NULL REFERENCES capability_definitions(id) ON DELETE CASCADE,
		version INTEGER NOT NULL,
		name VARCHAR(128) NOT NULL,
		description TEXT NOT NULL DEFAULT '',
		spec JSONB NOT NULL,
		created_at TIMESTAMPTZ NOT NULL,
		created_by VARCHAR(36) REFERENCES users(id) ON DELETE SET NULL,
		PRIMARY KEY (definition_id, version)
	)`,
}

const capabilityDefinitionColumns = `id, name, description, spec, version, archived_at, created_at, created_by, updated_at, updated_by`

func isUniqueViolation(err error) bool {
	var pqErr *pq.Error
	return errors.As(err, &pqErr) && pqErr.Code == "23505"
}

func scanCapabilityDefinition(row rowScanner) (*common.CapabilityDefinition, error) {
	d := &common.CapabilityDefinition{}
	var spec []byte
	var archivedAt sql.NullTime
	var createdBy, updatedBy sql.NullString
	if err := row.Scan(&d.ID, &d.Name, &d.Description, &spec, &d.Version, &archivedAt,
		&d.CreatedAt, &createdBy, &d.UpdatedAt, &updatedBy); err != nil {
		return nil, err
	}
	if err := json.Unmarshal(spec, &d.CapabilitySpec); err != nil {
		return nil, fmt.Errorf("decode capability %s: %w", d.ID, err)
	}
	if archivedAt.Valid {
		t := common.FromDBTimestamp(archivedAt.Time)
		d.ArchivedAt = &t
	}
	d.CreatedAt = common.FromDBTimestamp(d.CreatedAt)
	d.UpdatedAt = common.FromDBTimestamp(d.UpdatedAt)
	d.CreatedBy = createdBy.String
	d.UpdatedBy = updatedBy.String
	return d, nil
}

// encodeCapabilitySpec marshals a spec. It holds only strings, slices and
// string maps, which json.Marshal cannot fail on.
func encodeCapabilitySpec(spec common.CapabilitySpec) []byte {
	raw, _ := json.Marshal(spec)
	return raw
}

func insertCapabilityVersion(ctx context.Context, tx *sql.Tx, d *common.CapabilityDefinition, spec []byte, at time.Time, by string) error {
	_, err := tx.ExecContext(ctx, `
		INSERT INTO capability_versions (definition_id, version, name, description, spec, created_at, created_by)
		VALUES ($1, $2, $3, $4, $5, $6, $7)`,
		d.ID, d.Version, d.Name, d.Description, spec, at, nullableString(by))
	return err
}

// CreateCapabilityDefinition stores d as version 1, attributed to createdBy.
// It fills in d's ID if empty, and its version and timestamps.
func (s *PostgresStore) CreateCapabilityDefinition(ctx context.Context, d *common.CapabilityDefinition, createdBy string) error {
	spec := encodeCapabilitySpec(d.CapabilitySpec)
	if d.ID == "" {
		d.ID = uuid.New().String()
	}
	now := time.Now().UTC()
	d.Version, d.CreatedAt, d.UpdatedAt, d.CreatedBy, d.UpdatedBy, d.ArchivedAt = 1, now, now, createdBy, createdBy, nil

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin: %w", err)
	}
	defer tx.Rollback()
	_, err = tx.ExecContext(ctx, `
		INSERT INTO capability_definitions (`+capabilityDefinitionColumns+`)
		VALUES ($1, $2, $3, $4, 1, NULL, $5, $6, $5, $6)`,
		d.ID, d.Name, d.Description, spec, now, nullableString(createdBy))
	if isUniqueViolation(err) {
		return ErrCapabilityNameTaken
	}
	if err != nil {
		return fmt.Errorf("create capability: %w", err)
	}
	if err := insertCapabilityVersion(ctx, tx, d, spec, now, createdBy); err != nil {
		return fmt.Errorf("create capability version: %w", err)
	}
	return tx.Commit()
}

// UpdateCapabilityDefinition stores d's name, description and spec as a new
// version, provided expectedVersion is still the current one. It fills in d's
// new version and audit fields.
func (s *PostgresStore) UpdateCapabilityDefinition(ctx context.Context, d *common.CapabilityDefinition, expectedVersion int, updatedBy string) error {
	spec := encodeCapabilitySpec(d.CapabilitySpec)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin: %w", err)
	}
	defer tx.Rollback()

	current, err := scanCapabilityDefinition(tx.QueryRowContext(ctx,
		`SELECT `+capabilityDefinitionColumns+` FROM capability_definitions WHERE id=$1 FOR UPDATE`, d.ID))
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return fmt.Errorf("load capability: %w", err)
	}
	if current.ArchivedAt != nil {
		return ErrCapabilityArchived
	}
	if current.Version != expectedVersion {
		return ErrCapabilityStale
	}
	now := time.Now().UTC()
	d.Version = current.Version + 1
	d.CreatedAt, d.CreatedBy = current.CreatedAt, current.CreatedBy
	d.UpdatedAt, d.UpdatedBy, d.ArchivedAt = now, updatedBy, nil
	_, err = tx.ExecContext(ctx, `
		UPDATE capability_definitions SET name=$2, description=$3, spec=$4, version=$5, updated_at=$6, updated_by=$7
		WHERE id=$1`,
		d.ID, d.Name, d.Description, spec, d.Version, now, nullableString(updatedBy))
	if isUniqueViolation(err) {
		return ErrCapabilityNameTaken
	}
	if err != nil {
		return fmt.Errorf("update capability: %w", err)
	}
	if err := insertCapabilityVersion(ctx, tx, d, spec, now, updatedBy); err != nil {
		return fmt.Errorf("store capability version: %w", err)
	}
	return tx.Commit()
}

// ArchiveCapabilityDefinition hides a definition from new use. Its versions
// stay readable. It reports false when the definition was already archived.
func (s *PostgresStore) ArchiveCapabilityDefinition(ctx context.Context, id, archivedBy string) (bool, error) {
	res, err := s.db.ExecContext(ctx, `
		UPDATE capability_definitions SET archived_at=$2, updated_at=$2, updated_by=$3
		WHERE id=$1 AND archived_at IS NULL`, id, time.Now().UTC(), nullableString(archivedBy))
	if err != nil {
		return false, fmt.Errorf("archive capability: %w", err)
	}
	if n, _ := res.RowsAffected(); n > 0 {
		return true, nil
	}
	if _, err := s.GetCapabilityDefinition(ctx, id); err != nil {
		return false, err
	}
	return false, nil
}

// GetCapabilityDefinition returns a definition in its current version.
func (s *PostgresStore) GetCapabilityDefinition(ctx context.Context, id string) (*common.CapabilityDefinition, error) {
	d, err := scanCapabilityDefinition(s.db.QueryRowContext(ctx,
		`SELECT `+capabilityDefinitionColumns+` FROM capability_definitions WHERE id=$1`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get capability: %w", err)
	}
	return d, nil
}

// ListCapabilityDefinitions returns definitions by name, archived ones only
// when includeArchived is set.
func (s *PostgresStore) ListCapabilityDefinitions(ctx context.Context, includeArchived bool) ([]*common.CapabilityDefinition, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT `+capabilityDefinitionColumns+` FROM capability_definitions
		WHERE $1 OR archived_at IS NULL
		ORDER BY lower(name), created_at`, includeArchived)
	if err != nil {
		return nil, fmt.Errorf("list capabilities: %w", err)
	}
	defer rows.Close()
	out := []*common.CapabilityDefinition{}
	for rows.Next() {
		d, err := scanCapabilityDefinition(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

const capabilityVersionColumns = `definition_id, version, name, description, spec, created_at, created_by`

func scanCapabilityVersion(row rowScanner) (*common.CapabilityVersion, error) {
	v := &common.CapabilityVersion{}
	var spec []byte
	var createdBy sql.NullString
	if err := row.Scan(&v.DefinitionID, &v.Version, &v.Name, &v.Description, &spec, &v.CreatedAt, &createdBy); err != nil {
		return nil, err
	}
	if err := json.Unmarshal(spec, &v.CapabilitySpec); err != nil {
		return nil, fmt.Errorf("decode capability %s v%d: %w", v.DefinitionID, v.Version, err)
	}
	v.CreatedAt = common.FromDBTimestamp(v.CreatedAt)
	v.CreatedBy = createdBy.String
	return v, nil
}

// ListCapabilityVersions returns every version of a definition, newest first.
func (s *PostgresStore) ListCapabilityVersions(ctx context.Context, id string) ([]*common.CapabilityVersion, error) {
	if _, err := s.GetCapabilityDefinition(ctx, id); err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT `+capabilityVersionColumns+` FROM capability_versions
		WHERE definition_id=$1 ORDER BY version DESC`, id)
	if err != nil {
		return nil, fmt.Errorf("list capability versions: %w", err)
	}
	defer rows.Close()
	out := []*common.CapabilityVersion{}
	for rows.Next() {
		v, err := scanCapabilityVersion(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// GetCapabilityVersion returns one version of a definition, archived or not.
func (s *PostgresStore) GetCapabilityVersion(ctx context.Context, id string, version int) (*common.CapabilityVersion, error) {
	v, err := scanCapabilityVersion(s.db.QueryRowContext(ctx, `
		SELECT `+capabilityVersionColumns+` FROM capability_versions
		WHERE definition_id=$1 AND version=$2`, id, version))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get capability version: %w", err)
	}
	return v, nil
}
