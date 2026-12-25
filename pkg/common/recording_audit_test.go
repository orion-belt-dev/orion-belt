package common

import (
	"errors"
	"testing"
)

func TestNewRecordingFailedAudit(t *testing.T) {
	s := NewSession("u1", "m1", "root", "/rec")
	l := NewRecordingFailedAudit(s, "10.0.0.1", errors.New("disk full"))
	if l.Action != ActionRecordingFailed || l.UserID != "u1" || l.Resource != "session:"+s.ID || l.Metadata["error"] != "disk full" || l.Metadata["machine_id"] != "m1" {
		t.Errorf("entry = %+v", l)
	}
}
