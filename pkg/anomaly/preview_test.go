package anomaly

import (
	"fmt"
	"testing"

	"github.com/orion-belt-dev/orion-belt/pkg/common"
)

func TestReplayComparesSettings(t *testing.T) {
	var history []*common.Session
	for i := 0; i < 4; i++ {
		history = append(history, session(fmt.Sprint("p", i), "web", 9+i)) // 09-12
	}
	late := session("late", "web", 20)
	first := session("first", "app", 23)
	history = append(history, late, first)
	machines := map[string]*common.Machine{"web": ordinary, "app": medium}

	proposed := defaults
	proposed.MinHistory = 4
	proposed.FirstAccessMinSensitivity = common.SensitivityMedium

	got := Replay(defaults, proposed, []*common.Session{late, first, session("gone", "missing", 1)},
		map[string][]*common.Session{"u1": history}, machines)

	if got.SessionsChecked != 2 {
		t.Errorf("sessions checked = %d, want 2 (unknown machine skipped)", got.SessionsChecked)
	}
	if got.Current[KindOffHours] != 0 || got.Current[KindFirstAccess] != 0 {
		t.Errorf("current counts = %v", got.Current)
	}
	// "late" has 4 earlier sessions at 09-12; "first" has 5 including "late".
	if got.Proposed[KindOffHours] != 2 || got.Proposed[KindFirstAccess] != 1 {
		t.Errorf("proposed counts = %v", got.Proposed)
	}
	if len(got.Changes) != 2 || got.Changes[0].SessionID != "late" || len(got.Changes[0].Current) != 0 ||
		fmt.Sprint(got.Changes[1].Proposed) != "[first_time_access off_hours]" {
		t.Errorf("changes = %+v", got.Changes)
	}
}

func TestReplayOnlyLooksBackAndCapsChanges(t *testing.T) {
	var sessions []*common.Session
	for i := 0; i < MaxPreviewChanges+5; i++ {
		s := session(fmt.Sprint("s", i), "db", 10)
		s.UserID = fmt.Sprint("user", i)
		sessions = append(sessions, s)
	}
	off := defaults
	off.FirstAccessEnabled = false
	// Every session is a first visit to a high machine: flagged by the
	// defaults, not by the proposal.
	got := Replay(defaults, off, sessions, map[string][]*common.Session{}, map[string]*common.Machine{"db": sensitive})
	if got.Current[KindFirstAccess] != len(sessions) || got.Proposed[KindFirstAccess] != 0 {
		t.Fatalf("counts = %v / %v", got.Current, got.Proposed)
	}
	if len(got.Changes) != MaxPreviewChanges || !got.ChangesTruncated {
		t.Errorf("changes = %d truncated=%v", len(got.Changes), got.ChangesTruncated)
	}

	// A later visit must not hide an earlier first visit.
	early, later := session("early", "db", 8), session("later", "db", 12)
	got = Replay(defaults, defaults, []*common.Session{early}, map[string][]*common.Session{"u1": {later, early}},
		map[string]*common.Machine{"db": sensitive})
	if got.Current[KindFirstAccess] != 1 {
		t.Errorf("first visit hidden by a later one: %v", got.Current)
	}
}
