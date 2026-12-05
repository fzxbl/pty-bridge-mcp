package session

import (
	"testing"

	"github.com/fzxbl/terminal-mcp/internal/config"
)

// open 默认阻塞到会话就绪再返回 state=idle，而非先返回 loading 把握手埋到下一次 terminal_status。
func TestOpenBlocksUntilReady(t *testing.T) {
	config.Load("")
	InitStore(4)
	t.Cleanup(func() { cleanupSessions(t) })

	res, err := Open("local", "", "", "owner-x")
	if err != nil {
		t.Fatal(err)
	}
	if res["state"] != "idle" {
		t.Fatalf("Open state = %q, want idle (must block until ready)", res["state"])
	}
}

// 握手失败（首进程就绪前退出）时，open 返回 state=dead 且带原因，不把失败埋到下一次 terminal_status。
// 会话已建起，失败体现在 state/error 而非 Go error。
func TestOpenReturnsDeadOnHandshakeFailure(t *testing.T) {
	config.Load("")
	InitStore(4)
	t.Cleanup(func() { cleanupSessions(t) })

	res, err := Open("local", "exit 3", "", "")
	if err != nil {
		t.Fatalf("unexpected Go error: %v", err)
	}
	if res["state"] != "dead" {
		t.Fatalf("Open state = %q, want dead on handshake failure", res["state"])
	}
	if res["error"] == "" {
		t.Fatal("Open on dead must carry an error reason")
	}
}
