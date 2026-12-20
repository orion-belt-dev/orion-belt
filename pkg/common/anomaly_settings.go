package common

import (
	"fmt"
	"time"
)

// Limits on the anomaly thresholds an admin may set.
const (
	AnomalyMaxHistoryLimit  = 5000
	AnomalyMaxHourTolerance = 6
)

// AnomalySettings are the thresholds the anomaly detector judges sessions
// by. They are read on every check, so a change applies to the next session
// without a restart.
type AnomalySettings struct {
	// FirstAccessEnabled flags a user's first session on a sensitive machine.
	FirstAccessEnabled bool `json:"first_access_enabled"`
	// FirstAccessMinSensitivity is the lowest machine sensitivity that
	// counts as sensitive for first access: medium or high.
	FirstAccessMinSensitivity string `json:"first_access_min_sensitivity"`
	// OffHoursEnabled flags sessions started outside the user's usual hours.
	OffHoursEnabled bool `json:"off_hours_enabled"`
	// HistoryLimit bounds how many of the user's past sessions are read.
	HistoryLimit int `json:"history_limit"`
	// MinHistory is how many past sessions a user needs before off-hours is
	// judged.
	MinHistory int `json:"min_history"`
	// HourTolerance widens the usual hours by this many hours either side.
	HourTolerance int `json:"hour_tolerance"`

	UpdatedAt time.Time `json:"updated_at"`
	UpdatedBy string    `json:"updated_by,omitempty"`
}

// DefaultAnomalySettings are the thresholds used until an admin sets any.
func DefaultAnomalySettings() AnomalySettings {
	return AnomalySettings{
		FirstAccessEnabled:        true,
		FirstAccessMinSensitivity: SensitivityHigh,
		OffHoursEnabled:           true,
		HistoryLimit:              500,
		MinHistory:                10,
		HourTolerance:             1,
	}
}

// Validate rejects thresholds the detector cannot use.
func (s AnomalySettings) Validate() error {
	if s.FirstAccessMinSensitivity != SensitivityMedium && s.FirstAccessMinSensitivity != SensitivityHigh {
		return fmt.Errorf("first_access_min_sensitivity must be %q or %q", SensitivityMedium, SensitivityHigh)
	}
	if s.HistoryLimit < 1 || s.HistoryLimit > AnomalyMaxHistoryLimit {
		return fmt.Errorf("history_limit must be between 1 and %d", AnomalyMaxHistoryLimit)
	}
	if s.MinHistory < 1 || s.MinHistory > s.HistoryLimit {
		return fmt.Errorf("min_history must be between 1 and history_limit (%d)", s.HistoryLimit)
	}
	if s.HourTolerance < 0 || s.HourTolerance > AnomalyMaxHourTolerance {
		return fmt.Errorf("hour_tolerance must be between 0 and %d", AnomalyMaxHourTolerance)
	}
	return nil
}

// SensitivityAtLeast reports whether sensitivity is min or higher.
func SensitivityAtLeast(sensitivity, min string) bool {
	r, ok := sensitivityRank[sensitivity]
	return ok && r >= sensitivityRank[min]
}

// AnomalyPreviewChange is a session whose flags differ between the settings
// in force and proposed ones.
type AnomalyPreviewChange struct {
	SessionID string    `json:"session_id"`
	UserID    string    `json:"user_id"`
	MachineID string    `json:"machine_id"`
	StartTime time.Time `json:"start_time"`
	Current   []string  `json:"current"`
	Proposed  []string  `json:"proposed"`
}

// AnomalyPreview compares the flags two settings raise over the same
// sessions, counted by anomaly kind.
type AnomalyPreview struct {
	SessionsChecked int                    `json:"sessions_checked"`
	Current         map[string]int         `json:"current"`
	Proposed        map[string]int         `json:"proposed"`
	Changes         []AnomalyPreviewChange `json:"changes"`
	// ChangesTruncated is set when more sessions differ than Changes lists.
	ChangesTruncated bool `json:"changes_truncated"`
}
