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

// commandMigrations create the table of command allow and deny rules.
var commandMigrations = []string{
	`CREATE TABLE IF NOT EXISTS command_rules (
		id VARCHAR(36) PRIMARY KEY,
		name VARCHAR(100) NOT NULL,
		machine_id VARCHAR(36) REFERENCES machines(id) ON DELETE CASCADE,
		machine_tags JSONB,
		allow_patterns TEXT[] NOT NULL DEFAULT '{}',
		deny_patterns TEXT[] NOT NULL DEFAULT '{}',
		created_by VARCHAR(36) REFERENCES users(id) ON DELETE SET NULL,
		created_at TIMESTAMPTZ NOT NULL,
		updated_at TIMESTAMPTZ NOT NULL
	)`,
}

const commandRuleColumns = `id, name, COALESCE(machine_id, ''), machine_tags, allow_patterns, deny_patterns,
	COALESCE(created_by, ''), created_at, updated_at`

func scanCommandRule(row interface{ Scan(...any) error }) (*common.CommandRule, error) {
	r := &common.CommandRule{}
	var tags []byte
	var allow, deny pq.StringArray
	if err := row.Scan(&r.ID, &r.Name, &r.MachineID, &tags, &allow, &deny, &r.CreatedBy, &r.CreatedAt, &r.UpdatedAt); err != nil {
		return nil, err
	}
	if len(tags) > 0 && string(tags) != "null" {
		if err := json.Unmarshal(tags, &r.MachineTags); err != nil {
			return nil, fmt.Errorf("decode command rule %s tags: %w", r.ID, err)
		}
	}
	r.Allow, r.Deny = []string(allow), []string(deny)
	if len(r.Allow) == 0 {
		r.Allow = nil
	}
	if len(r.Deny) == 0 {
		r.Deny = nil
	}
	r.CreatedAt = common.FromDBTimestamp(r.CreatedAt)
	r.UpdatedAt = common.FromDBTimestamp(r.UpdatedAt)
	return r, nil
}

func commandTagsJSON(tags map[string]string) any {
	if len(tags) == 0 {
		return nil
	}
	// A map of strings: json.Marshal cannot fail on it.
	raw, _ := json.Marshal(tags)
	return raw
}

// ListCommandRules returns every command rule by name.
func (s *PostgresStore) ListCommandRules(ctx context.Context) ([]*common.CommandRule, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+commandRuleColumns+` FROM command_rules ORDER BY name, created_at, id`)
	if err != nil {
		return nil, fmt.Errorf("list command rules: %w", err)
	}
	defer rows.Close()
	out := []*common.CommandRule{}
	for rows.Next() {
		r, err := scanCommandRule(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// GetCommandRule returns one rule, or ErrNotFound.
func (s *PostgresStore) GetCommandRule(ctx context.Context, id string) (*common.CommandRule, error) {
	r, err := scanCommandRule(s.db.QueryRowContext(ctx, `SELECT `+commandRuleColumns+` FROM command_rules WHERE id=$1`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get command rule: %w", err)
	}
	return r, nil
}

// CreateCommandRule stores r, setting its ID and timestamps.
func (s *PostgresStore) CreateCommandRule(ctx context.Context, r *common.CommandRule) error {
	now := time.Now().UTC()
	r.ID = uuid.New().String()
	r.CreatedAt, r.UpdatedAt = now, now
	_, err := s.db.ExecContext(ctx, `INSERT INTO command_rules
		(id, name, machine_id, machine_tags, allow_patterns, deny_patterns, created_by, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $8)`,
		r.ID, r.Name, nullableString(r.MachineID), commandTagsJSON(r.MachineTags),
		pq.Array(emptyIfNil(r.Allow)), pq.Array(emptyIfNil(r.Deny)), nullableString(r.CreatedBy), now)
	if err != nil {
		return fmt.Errorf("create command rule: %w", err)
	}
	return nil
}

// UpdateCommandRule replaces everything but the ID and creation fields.
func (s *PostgresStore) UpdateCommandRule(ctx context.Context, r *common.CommandRule) error {
	r.UpdatedAt = time.Now().UTC()
	res, err := s.db.ExecContext(ctx, `UPDATE command_rules SET name=$2, machine_id=$3, machine_tags=$4,
		allow_patterns=$5, deny_patterns=$6, updated_at=$7 WHERE id=$1`,
		r.ID, r.Name, nullableString(r.MachineID), commandTagsJSON(r.MachineTags),
		pq.Array(emptyIfNil(r.Allow)), pq.Array(emptyIfNil(r.Deny)), r.UpdatedAt)
	if err != nil {
		return fmt.Errorf("update command rule: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// DeleteCommandRule removes a rule, or returns ErrNotFound.
func (s *PostgresStore) DeleteCommandRule(ctx context.Context, id string) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM command_rules WHERE id=$1`, id)
	if err != nil {
		return fmt.Errorf("delete command rule: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}
