package session

import (
	"os/exec"
	"strings"
	"testing"

	"github.com/fzxbl/terminal-mcp/internal/config"
)

// runStartArgs 直接 exec BuildStartArgs 的产物并返回合并输出，用于验证「首进程启动时」的真实环境。
func runStartArgs(t *testing.T, command string) (string, error) {
	t.Helper()
	name, args := BuildStartArgs("local", command)
	out, err := exec.Command(name, args...).CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

// TestBuildStartArgsLocalCommandResourceLimit 回归：配置 resource_limit_cmd 时，local 自定义命令
// 必须在其第一条指令执行前就处于限额内（此前限额经 PTY 事后注入，自定义命令完全绕过）。
func TestBuildStartArgsLocalCommandResourceLimit(t *testing.T) {
	c := config.Load("")
	c.ResourceLimitCmd = "ulimit -n 137"
	defer func() { c.ResourceLimitCmd = "" }()

	out, err := runStartArgs(t, "echo s=$(ulimit -Sn) h=$(ulimit -Hn)")
	if err != nil || out != "s=137 h=137" {
		t.Fatalf("custom command must start under resource limit, got %q err=%v", out, err)
	}
	// 自定义命令按位置参数透传，不被包装脚本二次解析（含引号/$1 也原样执行）。
	out, err = runStartArgs(t, `printf '%s\n' "a'b" '$1'`)
	if err != nil || out != "a'b\n$1" {
		t.Fatalf("custom command altered by wrapper: %q err=%v", out, err)
	}
}

// TestBuildStartArgsLocalCommandResourceLimitBestEffort 与普通会话一致：单条限额失败不阻断，
// 其余限额照常生效，自定义命令仍会执行。
func TestBuildStartArgsLocalCommandResourceLimitBestEffort(t *testing.T) {
	c := config.Load("")
	c.ResourceLimitCmd = "ulimit -n bogus 2>/dev/null; ulimit -n 137"
	defer func() { c.ResourceLimitCmd = "" }()

	out, err := runStartArgs(t, "echo h=$(ulimit -Hn)")
	if err != nil || out != "h=137" {
		t.Fatalf("best-effort limits should still apply and command run, got %q err=%v", out, err)
	}
}

func TestBuildArgvStartWithResourceLimit(t *testing.T) {
	c := config.Load("")
	name, args := BuildArgvStart("prog", []string{"--a", "b c"})
	if name != "prog" || len(args) != 2 || args[0] != "--a" || args[1] != "b c" {
		t.Fatalf("no limit: got %q %v", name, args)
	}
	c.ResourceLimitCmd = "ulimit -n 137"
	defer func() { c.ResourceLimitCmd = "" }()
	name, args = BuildArgvStart("prog", []string{"--a", "b c"})
	want := []string{"-c", "ulimit -n 137\nexec \"$@\"", "sh", "prog", "--a", "b c"}
	if name != "sh" || strings.Join(args, "\x00") != strings.Join(want, "\x00") {
		t.Fatalf("with limit: got %q %q, want sh %q", name, args, want)
	}
	// 限额在 argv 程序启动前生效，argv 原样透传。
	name, args = BuildArgvStart("sh", []string{"-c", `echo n=$(ulimit -Sn) "$1"`, "sh", "x y"})
	out, err := exec.Command(name, args...).CombinedOutput()
	if err != nil || strings.TrimSpace(string(out)) != "n=137 x y" {
		t.Fatalf("limit/argv not applied: %q err=%v", out, err)
	}
}
