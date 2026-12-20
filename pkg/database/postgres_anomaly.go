package database

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/orion-belt-dev/orion-belt/pkg/common"
)

// anomalyMigrations create the singleton row holding the anomaly detector's
// thresholds.
var anomalyMigrations = []string{
	`CREATE TABLE IF NOT EXISTS anomaly_settings (
		id SMALLINT PRIMARY KEY CHECK (id = 1),
		settings JSONB NOT NULL,
		updated_at TIMESTAMPTZ NOT NULL,
		updated_by VARCHAR(36) REFERENCES users(id) ON DELETE SET NULL
	)`,
}

// anomalySettingsDoc is the stored part of AnomalySettings.
type anomalySettingsDoc struct {
	FirstAccessEnabled        bool   `json:"first_access_enabled"`
	FirstAccessMinSensitivity string `json:"first_access_min_sensitivity"`
	OffHoursEnabled           bool   `json:"off_hours_enabled"`
	HistoryLimit              int    `json:"history_limit"`
	MinHistory                int    `json:"min_history"`
	HourTolerance             int    `json:"hour_tolerance"`
}

// GetAnomalySettings returns the anomaly thresholds, or nil when none have
// been set.
func (s *PostgresStore) GetAnomalySettings(ctx context.Context) (*common.AnomalySettings, error) {
	var raw []byte
	var updatedBy sql.NullString
	out := &common.AnomalySettings{}
	err := s.db.QueryRowContext(ctx, `SELECT settings, updated_at, updated_by FROM anomaly_settings WHERE id=1`).
		Scan(&raw, &out.UpdatedAt, &updatedBy)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("failed to get anomaly settings: %w", err)
	}
	var doc anomalySettingsDoc
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, fmt.Errorf("failed to decode anomaly settings: %w", err)
	}
	out.FirstAccessEnabled = doc.FirstAccessEnabled
	out.FirstAccessMinSensitivity = doc.FirstAccessMinSensitivity
	out.OffHoursEnabled = doc.OffHoursEnabled
	out.HistoryLimit = doc.HistoryLimit
	out.MinHistory = doc.MinHistory
	out.HourTolerance = doc.HourTolerance
	out.UpdatedAt = common.FromDBTimestamp(out.UpdatedAt)
	out.UpdatedBy = updatedBy.String
	return out, nil
}

// UpsertAnomalySettings replaces the anomaly thresholds, attributed to
// updatedBy.
func (s *PostgresStore) UpsertAnomalySettings(ctx context.Context, settings *common.AnomalySettings, updatedBy string) error {
	// Plain bools, ints and strings: json.Marshal cannot fail on them.
	raw, _ := json.Marshal(anomalySettingsDoc{
		FirstAccessEnabled:        settings.FirstAccessEnabled,
		FirstAccessMinSensitivity: settings.FirstAccessMinSensitivity,
		OffHoursEnabled:           settings.OffHoursEnabled,
		HistoryLimit:              settings.HistoryLimit,
		MinHistory:                settings.MinHistory,
		HourTolerance:             settings.HourTolerance,
	})
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO anomaly_settings (id, settings, updated_at, updated_by) VALUES (1, $1, $2, $3)
		ON CONFLICT (id) DO UPDATE SET settings=EXCLUDED.settings, updated_at=EXCLUDED.updated_at, updated_by=EXCLUDED.updated_by`,
		raw, time.Now(), nullableString(updatedBy))
	if err != nil {
		return fmt.Errorf("failed to save anomaly settings: %w", err)
	}
	return nil
}
