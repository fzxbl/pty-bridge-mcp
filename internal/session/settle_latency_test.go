package session

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/fzxbl/terminal-mcp/internal/config"
)

// fakeLatencyShell 模拟高延迟远端 shell（如 siflow pod 的 pod-exec WebSocket 终端）：
//   - stty -echo 关掉本地 PTY 回显——真实远端的命令回显要走网络，本地 PTY 的即时回显会掩盖竞态。
//   - 每收到一行命令，先 sleep 再回显命令、打印真实输出、重打印哨兵提示符。
//
// 于是「写入命令」到「本条回显到达」之间有一个窗口：tail 仍停在上一条命令遗留的哨兵提示符，
// 且 lastByte 陈旧（静默条件已满足）。有 bug 的 settle 逻辑会在这个窗口里误判命令已结束。
const fakeLatencyShell = `stty -echo 2>/dev/null
PROMPT='@@PTYSESS@@EXIT=0@@PTYSESS@@> '
printf '%s' "$PROMPT"
while IFS= read -r line; do
  sleep "${FAKE_DELAY:-0.8}"
  printf '%s\r\n' "$line"
  case "$line" in
    *FAKE_OUT*) printf 'FAKE_REAL_OUTPUT\r\n' ;;
  esac
  printf '%s' "$PROMPT"
done
`

// TestSendWaitsForRemoteEchoNotStalePrompt 复现并守护「远端高延迟下 Send 误判命令已结束」的回归：
// Send 必须等到本条命令自己的回显/提示符出现，而不能把上一条命令遗留的提示符当作本条已结束。
func TestSendWaitsForRemoteEchoNotStalePrompt(t *testing.T) {
	config.Load("")
	InitStore(4)

	dir := t.TempDir()
	script := filepath.Join(dir, "fakeshell.sh")
	if err := os.WriteFile(script, []byte(fakeLatencyShell), 0o644); err != nil {
		t.Fatal(err)
	}

	res, err := OpenArgv("/bin/sh", []string{script}, "")
	if err != nil {
		t.Fatalf("OpenArgv: %v", err)
	}
	id := res["session_id"]
	defer Close(id)

	ready := false
	for i := 0; i < 100; i++ {
		if Status(id).State == "idle" {
			ready = true
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if !ready {
		t.Fatalf("session not ready: %+v", Status(id))
	}

	// 排掉 init 脚本那条命令引发的延迟回显噪声，并把交付游标推到当前末尾。
	time.Sleep(1200 * time.Millisecond)
	Read(id, ReadArgs{Mode: "since_last"})
	// 让 lastByte 陈旧超过 QuietWindow(300ms)，构造「静默已满足」的前置条件。
	time.Sleep(500 * time.Millisecond)

	start := time.Now()
	env := Send(id, "run FAKE_OUT", 5000)
	elapsed := time.Since(start)

	// 修复前：Send 命中上一条遗留的哨兵提示符，~50ms 秒退，state=idle 但 output 为空。
	// 修复后：Send 阻塞到本条命令真正结束（≈FAKE_DELAY），返回带本条真实输出。
	if elapsed < 400*time.Millisecond {
		t.Errorf("Send 过早返回（%v），应阻塞到本条命令结束（≈800ms）——命中了上一条命令遗留的提示符", elapsed)
	}
	if !strings.Contains(env.Output, "FAKE_REAL_OUTPUT") {
		t.Errorf("Send.Output 未含本条命令的真实输出：state=%q output=%q", env.State, env.Output)
	}
	if env.State != "idle" {
		t.Errorf("state=%q, want idle", env.State)
	}
}
