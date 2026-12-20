package api

import (
	"context"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/orion-belt-dev/orion-belt/pkg/anomaly"
	"github.com/orion-belt-dev/orion-belt/pkg/common"
)

func TestAnomalySettingsAdminOnlyValidatedAndAudited(t *testing.T) {
	e := newEnv(t, nil)
	r := e.do(http.MethodGet, "/api/v1/admin/anomaly-settings", e.operatorKey, nil)
	e.expect(r, http.StatusOK)
	got := r.obj(t)
	if got["min_history"] != float64(10) || got["hour_tolerance"] != float64(1) || got["first_access_min_sensitivity"] != "high" {
		t.Errorf("defaults = %s", r.body)
	}

	body := map[string]any{
		"first_access_enabled": true, "first_access_min_sensitivity": "medium", "off_hours_enabled": true,
		"history_limit": 100, "min_history": 3, "hour_tolerance": 0,
	}
	e.expect(e.do(http.MethodPut, "/api/v1/admin/anomaly-settings", e.operatorKey, body), http.StatusForbidden)
	e.expect(e.do(http.MethodPut, "/api/v1/admin/anomaly-settings", e.adminKey, `{`), http.StatusBadRequest)
	bad := map[string]any{"first_access_min_sensitivity": "high", "history_limit": 10, "min_history": 11}
	e.expect(e.do(http.MethodPut, "/api/v1/admin/anomaly-settings", e.adminKey, bad), http.StatusBadRequest)

	r = e.do(http.MethodPut, "/api/v1/admin/anomaly-settings", e.adminKey, body)
	e.expect(r, http.StatusOK)
	if r.obj(t)["min_history"] != float64(3) || r.obj(t)["updated_by"] != e.admin.ID {
		t.Errorf("saved = %s", r.body)
	}
	logs := e.auditLogsFor("anomaly_settings.update")
	if len(logs) != 1 {
		t.Fatalf("audit entries = %d", len(logs))
	}
	before := logs[0].Metadata["before"].(map[string]any)
	after := logs[0].Metadata["after"].(map[string]any)
	if before["min_history"] != float64(10) || after["min_history"] != float64(3) {
		t.Errorf("audit metadata = %+v", logs[0].Metadata)
	}
}

// A change applies to the next session without a restart.
func TestAnomalySettingsApplyToNextSession(t *testing.T) {
	e := newEnv(t, nil)
	ctx := context.Background()
	app := e.taggedMachine("app-01", common.SensitivityMedium)
	s := common.NewSession(e.alice.ID, app.ID, "root", "")
	if err := e.store.CreateSession(ctx, s); err != nil {
		t.Fatal(err)
	}
	flags, err := anomalyCheck(e, s, app)
	if err != nil || len(flags) != 0 {
		t.Fatalf("default settings: flags=%v err=%v", flags, err)
	}
	e.expect(e.do(http.MethodPut, "/api/v1/admin/anomaly-settings", e.adminKey, map[string]any{
		"first_access_enabled": true, "first_access_min_sensitivity": "medium", "off_hours_enabled": true,
		"history_limit": 500, "min_history": 10, "hour_tolerance": 1,
	}), http.StatusOK)
	s2 := common.NewSession(e.bob.ID, app.ID, "root", "")
	if err := e.store.CreateSession(ctx, s2); err != nil {
		t.Fatal(err)
	}
	flags, err = anomalyCheck(e, s2, app)
	if err != nil || len(flags) != 1 || flags[0] != "first_time_access" {
		t.Fatalf("after change: flags=%v err=%v", flags, err)
	}
}

func TestAnomalySettingsPreview(t *testing.T) {
	e := newEnv(t, nil)
	ctx := context.Background()
	app := e.taggedMachine("app-01", common.SensitivityMedium)
	base := time.Now().UTC().Add(-48 * time.Hour).Truncate(time.Hour)
	for i := 0; i < 4; i++ {
		s := common.NewSession(e.alice.ID, app.ID, "root", "")
		s.StartTime = base.Add(time.Duration(i) * time.Minute)
		if err := e.store.CreateSession(ctx, s); err != nil {
			t.Fatal(err)
		}
	}
	late := common.NewSession(e.alice.ID, app.ID, "root", "")
	late.StartTime = base.Add(10 * time.Hour)
	if err := e.store.CreateSession(ctx, late); err != nil {
		t.Fatal(err)
	}

	proposed := map[string]any{
		"first_access_enabled": true, "first_access_min_sensitivity": "medium", "off_hours_enabled": true,
		"history_limit": 500, "min_history": 4, "hour_tolerance": 1,
	}
	e.expect(e.do(http.MethodPost, "/api/v1/admin/anomaly-settings/preview", e.aliceKey, proposed), http.StatusForbidden)
	e.expect(e.do(http.MethodPost, "/api/v1/admin/anomaly-settings/preview", e.operatorKey, map[string]any{"history_limit": 0}), http.StatusBadRequest)
	r := e.do(http.MethodPost, "/api/v1/admin/anomaly-settings/preview", e.operatorKey, proposed)
	e.expect(r, http.StatusOK)
	var out struct {
		SessionsChecked int            `json:"sessions_checked"`
		Current         map[string]int `json:"current"`
		Proposed        map[string]int `json:"proposed"`
		Changes         []struct {
			SessionID string   `json:"session_id"`
			Proposed  []string `json:"proposed"`
		} `json:"changes"`
	}
	r.json(t, &out)
	if out.Proposed["off_hours"] != 1 || out.Proposed["first_time_access"] != 1 || out.Current["off_hours"] != 0 {
		t.Errorf("preview = %s", r.body)
	}
	found := false
	for _, c := range out.Changes {
		if c.SessionID == late.ID && fmt.Sprint(c.Proposed) == "[off_hours]" {
			found = true
		}
	}
	if !found {
		t.Errorf("late session not among changes: %s", r.body)
	}
	if e.audited("anomaly_settings.update") {
		t.Error("a preview must not be audited as a change")
	}
	if s, _ := e.store.GetAnomalySettings(ctx); s != nil {
		t.Error("a preview must not save the settings")
	}
}

func anomalyCheck(e *env, s *common.Session, m *common.Machine) ([]string, error) {
	flags, err := anomaly.Check(context.Background(), e.store, s, m, "")
	var k []string
	for _, f := range flags {
		k = append(k, f.Kind)
	}
	return k, err
}
