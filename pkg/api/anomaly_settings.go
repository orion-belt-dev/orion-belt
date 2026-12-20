package api

import (
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/orion-belt-dev/orion-belt/pkg/anomaly"
	"github.com/orion-belt-dev/orion-belt/pkg/common"
)

// previewSessions is how many of the latest sessions a preview replays.
const previewSessions = 200

// getAnomalySettings returns the thresholds in force: the stored ones, or the
// defaults when none have been set.
func (s *APIServer) getAnomalySettings(c *gin.Context) {
	stored, err := s.store.GetAnomalySettings(c.Request.Context())
	if err != nil {
		s.logger.Error("Failed to get anomaly settings: %v", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to get anomaly settings"})
		return
	}
	if stored == nil {
		d := common.DefaultAnomalySettings()
		stored = &d
	}
	c.JSON(http.StatusOK, stored)
}

// bindAnomalySettings reads and validates a settings document. It answers
// the request itself when the body is unusable.
func bindAnomalySettings(c *gin.Context) (*common.AnomalySettings, bool) {
	var in common.AnomalySettings
	if err := c.ShouldBindJSON(&in); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return nil, false
	}
	if err := in.Validate(); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return nil, false
	}
	return &in, true
}

// putAnomalySettings replaces the thresholds. They apply to the next session
// that starts; no restart is needed.
func (s *APIServer) putAnomalySettings(c *gin.Context) {
	if !callerIsAdmin(c) {
		c.JSON(http.StatusForbidden, gin.H{"error": "only admins can change the anomaly settings"})
		return
	}
	in, ok := bindAnomalySettings(c)
	if !ok {
		return
	}
	ctx := c.Request.Context()
	before, err := anomaly.Settings(ctx, s.store)
	if err != nil {
		s.logger.Error("Failed to read anomaly settings: %v", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to read anomaly settings"})
		return
	}
	if err := s.store.UpsertAnomalySettings(ctx, in, c.GetString("user_id")); err != nil {
		s.logger.Error("Failed to save anomaly settings: %v", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to save anomaly settings"})
		return
	}
	s.recordAudit(c, "anomaly_settings.update", "anomaly_settings", map[string]interface{}{
		"before": anomalySettingsAudit(before),
		"after":  anomalySettingsAudit(*in),
	})
	saved, err := s.store.GetAnomalySettings(ctx)
	if err != nil || saved == nil {
		c.JSON(http.StatusOK, in)
		return
	}
	c.JSON(http.StatusOK, saved)
}

func anomalySettingsAudit(a common.AnomalySettings) map[string]interface{} {
	return map[string]interface{}{
		"first_access_enabled":         a.FirstAccessEnabled,
		"first_access_min_sensitivity": a.FirstAccessMinSensitivity,
		"off_hours_enabled":            a.OffHoursEnabled,
		"history_limit":                a.HistoryLimit,
		"min_history":                  a.MinHistory,
		"hour_tolerance":               a.HourTolerance,
	}
}

// previewAnomalySettings replays the latest sessions under the thresholds in
// force and under the posted ones, and reports which flags would change.
// Nothing is saved or audited.
func (s *APIServer) previewAnomalySettings(c *gin.Context) {
	proposed, ok := bindAnomalySettings(c)
	if !ok {
		return
	}
	ctx := c.Request.Context()
	current, err := anomaly.Settings(ctx, s.store)
	if err != nil {
		s.logger.Error("Failed to read anomaly settings: %v", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to read anomaly settings"})
		return
	}
	sessions, err := s.store.ListSessions(ctx, previewSessions, 0)
	if err != nil {
		s.logger.Error("Failed to list sessions for anomaly preview: %v", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to list sessions"})
		return
	}
	// Enough history to give the oldest replayed session a full window.
	depth := max(current.HistoryLimit, proposed.HistoryLimit) + previewSessions
	history := map[string][]*common.Session{}
	machines := map[string]*common.Machine{}
	for _, sess := range sessions {
		if _, seen := history[sess.UserID]; !seen {
			h, err := s.store.ListUserSessions(ctx, sess.UserID, depth, 0)
			if err != nil {
				s.logger.Error("Failed to list sessions of user %s for anomaly preview: %v", sess.UserID, err)
				c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to list sessions"})
				return
			}
			history[sess.UserID] = h
		}
		if _, seen := machines[sess.MachineID]; !seen {
			// A machine deleted since is skipped by the replay.
			if m, err := s.store.GetMachine(ctx, sess.MachineID); err == nil && m != nil {
				machines[sess.MachineID] = m
			}
		}
	}
	c.JSON(http.StatusOK, anomaly.Replay(current, *proposed, sessions, history, machines))
}
