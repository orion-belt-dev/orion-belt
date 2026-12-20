package common

import "testing"

func TestAnomalySettingsValidate(t *testing.T) {
	if err := DefaultAnomalySettings().Validate(); err != nil {
		t.Fatalf("defaults invalid: %v", err)
	}
	bad := map[string]func(*AnomalySettings){
		"sensitivity low":     func(s *AnomalySettings) { s.FirstAccessMinSensitivity = SensitivityLow },
		"sensitivity empty":   func(s *AnomalySettings) { s.FirstAccessMinSensitivity = "" },
		"history zero":        func(s *AnomalySettings) { s.HistoryLimit = 0 },
		"history too large":   func(s *AnomalySettings) { s.HistoryLimit = AnomalyMaxHistoryLimit + 1 },
		"min history zero":    func(s *AnomalySettings) { s.MinHistory = 0 },
		"min above limit":     func(s *AnomalySettings) { s.HistoryLimit, s.MinHistory = 5, 6 },
		"negative tolerance":  func(s *AnomalySettings) { s.HourTolerance = -1 },
		"tolerance too large": func(s *AnomalySettings) { s.HourTolerance = AnomalyMaxHourTolerance + 1 },
	}
	for name, mutate := range bad {
		s := DefaultAnomalySettings()
		mutate(&s)
		if s.Validate() == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	ok := DefaultAnomalySettings()
	ok.FirstAccessMinSensitivity, ok.HistoryLimit, ok.MinHistory, ok.HourTolerance = SensitivityMedium, 1, 1, 0
	if err := ok.Validate(); err != nil {
		t.Errorf("boundary values rejected: %v", err)
	}
}

func TestSensitivityAtLeast(t *testing.T) {
	cases := []struct {
		s, min string
		want   bool
	}{
		{SensitivityHigh, SensitivityHigh, true},
		{SensitivityMedium, SensitivityHigh, false},
		{SensitivityHigh, SensitivityMedium, true},
		{SensitivityMedium, SensitivityMedium, true},
		{SensitivityLow, SensitivityMedium, false},
		{"bogus", SensitivityMedium, false},
	}
	for _, c := range cases {
		if got := SensitivityAtLeast(c.s, c.min); got != c.want {
			t.Errorf("SensitivityAtLeast(%q, %q) = %v", c.s, c.min, got)
		}
	}
}
