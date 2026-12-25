package common

// ActionRecordingFailed is audited when a finished session's recording could
// not be written, so the missing file is on record.
const ActionRecordingFailed = "session.recording.failed"

// NewRecordingFailedAudit is the audit entry for a recording lost to err.
func NewRecordingFailedAudit(session *Session, ip string, err error) *AuditLog {
	return NewAuditLog(session.UserID, ActionRecordingFailed, "session:"+session.ID, ip, map[string]interface{}{
		"machine_id":  session.MachineID,
		"remote_user": session.RemoteUser,
		"source":      session.Source,
		"error":       err.Error(),
	})
}
