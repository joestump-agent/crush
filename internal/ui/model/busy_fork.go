package model

// isCurrentSessionBusy reports whether the agent is actively processing a
// request for the session the user is currently viewing. Unlike
// isAgentBusy, activity in another session does not make the current
// session appear busy. A pure cache read, called from render paths; a
// value cached for a different session reads as idle until the off-thread
// refresh for this session lands.
func (m *UI) isCurrentSessionBusy() bool {
	if m.bangCancel != nil {
		return true
	}
	if !m.hasSession() || m.com == nil || m.com.Workspace == nil {
		return false
	}
	if m.probedSession != m.session.ID {
		return false
	}
	return m.probedSessionBusy
}
