package session

import "testing"

// 反馈 1：terminal_list 的 status 必须与 terminal_status 的 state 同词。
// 就绪会话在 Status 里是 "idle"，List 不得再暴露内部词 "ready"。
func TestListStatusMatchesStatusState(t *testing.T) {
	InitStore(4)
	t.Cleanup(func() { cleanupSessions(t) })

	id := openLocalReady(t)
	if got := Status(id).State; got != "idle" {
		t.Fatalf("precondition: Status state = %q, want idle", got)
	}
	listed := List()
	if len(listed) != 1 {
		t.Fatalf("List returned %d sessions, want 1: %v", len(listed), listed)
	}
	if got := listed[0]["status"]; got != "idle" {
		t.Fatalf("List status = %q, want idle (must match terminal_status state)", got)
	}
}
