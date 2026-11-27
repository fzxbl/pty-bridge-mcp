package session

import (
	"strings"
	"unicode"

	"github.com/fzxbl/terminal-mcp/internal/config"
)

// BuildStartArgs 构造 exec 的 name+args。
//
//	mode=local: 直接跑 shell/command（command 为空则用 default_shell）；配置了 resource_limit_cmd 时
//	            自定义命令以 sh -c '<limit>; exec sh -c "$1"' sh <command> 启动，限额先于命令生效
//	mode=ssh:   ssh <ssh_opts> -- <ssh_user>@<host> 'TERM=xterm-256color bash --norc --noprofile'
//	            （"--" 让 target 永不被 ssh 当作选项解析；host 的合法性由 Open 经 validSSHHost 先行校验）
//	            若配置了 ssh_login_prologue，则以 sh -c '<prologue> </dev/null && exec "$@"' 包一层，
//	            让鉴证在本地同一 PTY 会话内先完成、再 exec 进 ssh（不残留本地交互 shell）。
//
// hostOrCommand: ssh 模式为目标 host；local 模式为可选自定义命令（空则默认 shell）。
func BuildStartArgs(mode, hostOrCommand string) (string, []string) {
	c := config.Get()
	switch mode {
	case "ssh":
		sshOpts := strings.Fields(c.SSHOpts)
		target := hostOrCommand
		if c.SSHUser != "" {
			target = c.SSHUser + "@" + hostOrCommand
		}
		const remoteRun = "TERM=xterm-256color bash --norc --noprofile"
		if prologue := strings.TrimSpace(c.SSHLoginPrologue); prologue != "" {
			// sh -c '{ <prologue>; } </dev/null && exec "$@"' sh ssh <opts...> <target> <remoteRun>
			// 整条 prologue（可含多条 && 串接）用 { ...; } 分组，成功后 exec 用 ssh 顶替进程，
			// 本地不残留交互 shell；prologue 失败则 && 短路、sh 退出结束会话，同样不落到本地 shell。
			// ssh 及参数经位置参数 "$@" 透传，shell 不二次解析 host，避免注入；分组 stdin 重定向自
			// /dev/null，防止任一前置命令吞掉随后写入的哨兵 PS1 初始化。
			inner := "{ " + prologue + "; } </dev/null && exec \"$@\""
			args := []string{"-c", inner, "sh", "ssh"}
			args = append(args, sshOpts...)
			args = append(args, "--", target, remoteRun)
			return "sh", args
		}
		args := append(sshOpts, "--", target, remoteRun)
		return "ssh", args
	default: // local
		if hostOrCommand != "" {
			// 资源限制必须在自定义命令第一条指令执行前生效：初始化脚本经 PTY 事后写入，对已在跑的
			// 自定义命令无效。故先在同一进程内执行 resource_limit_cmd（与普通会话一致：尽力而为，单条失败不
			// 阻断后续），再 exec 顶替为 sh -c "$1"；用户命令经位置参数透传，不被二次解析。
			if rl := strings.TrimSpace(c.ResourceLimitCmd); rl != "" {
				inner := rl + "\nexec sh -c \"$1\""
				return "sh", []string{"-c", inner, "sh", hostOrCommand}
			}
			return "sh", []string{"-c", hostOrCommand}
		}
		return c.DefaultShell, []string{"--norc", "--noprofile"}
	}
}

// validSSHHost 判定 ssh 目标是否可安全交给 ssh：非空、不以 "-" 开头（否则会被当作
// 选项，如 -oProxyCommand=... 可在本机执行任意命令）、不含空白或控制字符。
// 不限制主机范围：host、user@host、IP、[IPv6] 均可。
func validSSHHost(h string) bool {
	if h == "" || h[0] == '-' {
		return false
	}
	for _, r := range h {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			return false
		}
	}
	return true
}

// BuildArgvStart 构造 argv 会话（OpenArgv）的 exec name+args。未配置 resource_limit_cmd 时原样返回；
// 配置时以 sh -c '<limit>\nexec "$@"' sh <name> <args...> 启动：限额先于程序生效，argv 经位置参数
// 透传，不被二次解析。
func BuildArgvStart(name string, args []string) (string, []string) {
	rl := strings.TrimSpace(config.Get().ResourceLimitCmd)
	if rl == "" {
		return name, append([]string(nil), args...)
	}
	out := []string{"-c", rl + "\nexec \"$@\"", "sh", name}
	return "sh", append(out, args...)
}
