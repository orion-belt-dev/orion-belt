package anomaly

import (
	"slices"

	"github.com/orion-belt-dev/orion-belt/pkg/common"
)

// MaxPreviewChanges caps how many differing sessions a preview lists.
const MaxPreviewChanges = 50

// Replay judges each session under current and proposed, each time against
// the sessions its user started before it. history holds every user's
// sessions, any order; machines maps machine IDs to machines, and a session
// on a machine missing from it is skipped.
func Replay(current, proposed common.AnomalySettings, sessions []*common.Session, history map[string][]*common.Session, machines map[string]*common.Machine) common.AnomalyPreview {
	out := common.AnomalyPreview{
		Current:  map[string]int{KindFirstAccess: 0, KindOffHours: 0},
		Proposed: map[string]int{KindFirstAccess: 0, KindOffHours: 0},
		Changes:  []common.AnomalyPreviewChange{},
	}
	byUser := make(map[string][]*common.Session, len(history))
	for user, h := range history {
		sorted := slices.Clone(h)
		// Newest first, as ListUserSessions returns them.
		slices.SortFunc(sorted, func(a, b *common.Session) int { return b.StartTime.Compare(a.StartTime) })
		byUser[user] = sorted
	}
	for _, s := range sessions {
		m, ok := machines[s.MachineID]
		if !ok {
			continue
		}
		out.SessionsChecked++
		var before []*common.Session
		for _, h := range byUser[s.UserID] {
			if h.ID != s.ID && h.StartTime.Before(s.StartTime) {
				before = append(before, h)
			}
		}
		cur := kindsOf(Evaluate(current, s, m, limit(before, current.HistoryLimit)))
		prop := kindsOf(Evaluate(proposed, s, m, limit(before, proposed.HistoryLimit)))
		for _, k := range cur {
			out.Current[k]++
		}
		for _, k := range prop {
			out.Proposed[k]++
		}
		if slices.Equal(cur, prop) {
			continue
		}
		if len(out.Changes) == MaxPreviewChanges {
			out.ChangesTruncated = true
			continue
		}
		out.Changes = append(out.Changes, common.AnomalyPreviewChange{
			SessionID: s.ID, UserID: s.UserID, MachineID: s.MachineID,
			StartTime: s.StartTime, Current: cur, Proposed: prop,
		})
	}
	return out
}

func limit(past []*common.Session, n int) []*common.Session {
	if len(past) > n {
		return past[:n]
	}
	return past
}

func kindsOf(flags []Flag) []string {
	k := make([]string, 0, len(flags))
	for _, f := range flags {
		k = append(k, f.Kind)
	}
	return k
}
