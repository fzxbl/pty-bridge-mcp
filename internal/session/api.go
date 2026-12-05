package session

import (
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"net"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/fzxbl/terminal-mcp/internal/config"
)

// 本文件为 mcpserver 提供稳定的导出访问面：所有 MCP 工具只经这些薄包装调用会话逻辑，
// 不直接触碰 Session 的非导出字段、theStore 或 dispatch 等内部符号。
// Send/Read/Control/Status/Close/Envelope/BuildStartArgs 已在 session.go 中导出，直接复用。

// publicBase 是 terminal_url 的对外入口（scheme://host[:port]，不含挂载前缀）；
// 空则回退 listen_addr 推导。挂载前缀单独存在 pathPrefix 里，由 MountWebTerminal 给出。
var publicBase atomic.Value // string

// pathPrefix 是宿主把网页终端挂在哪个前缀之下（如 "/mcp"）；空表示挂在根上。
var pathPrefix atomic.Value // string

// SetPublicBaseURL 设置 terminal_url 的对外入口，形如 "https://mcp.example.com" 或
// "http://10.1.2.3:8080"：**它是给人点的入口**，可以是域名/VIP/负载均衡地址，不必是本节点
// 直连地址——网页终端的属主信息在路径里（…/terminal/<session_id>），落到任意节点都会被
// mcpserver.MountWebTerminal 注册的属主路由反代到属主节点。
//
// **不要在这里拼挂载前缀**：前缀由 MountWebTerminal 一次给出（宿主也只在那里说一次挂在哪），
// 两处都写会拼出双份前缀。base 末尾的 "/" 会被去掉；没写 scheme 时按 http:// 补全。
// 传空串恢复「按 listen_addr 推导」的单机默认行为。并发安全。
//
// 与 SetSelfAddr 正交：那个是**节点间拨号用的直连 host:port**（编码进 session_id），
// 只走内网、不进任何对外文本；本函数只影响交给人的链接。两者互不写对方，调用顺序无关。
func SetPublicBaseURL(base string) {
	publicBase.Store(normalizeBaseURL(base))
}

// SetPathPrefix 记下宿主把网页终端挂在哪个前缀之下，供 terminal_url 与跨节点转发推导实际
// 路径。唯一来源是 mcpserver.MountWebTerminal（挂载与声明同一次完成，不会两处写歪）。
func SetPathPrefix(prefix string) { pathPrefix.Store(prefix) }

// PathPrefix 返回宿主给的挂载前缀；未挂载时为空串。
func PathPrefix() string {
	p, _ := pathPrefix.Load().(string)
	return p
}

// normalizeBaseURL 归一化对外基础地址：去掉末尾斜杠、补全 scheme。空串原样返回。
func normalizeBaseURL(base string) string {
	base = strings.TrimRight(base, "/")
	if base == "" {
		return ""
	}
	if !strings.Contains(base, "://") {
		base = "http://" + base
	}
	return base
}

// terminalURL 拼只读终端页地址（TerminalHandler 提供该页面）：对外入口 + 宿主挂载前缀 +
// 本模块内部的 /view/terminal/ + id。入口优先取 SetPublicBaseURL，否则回退 listen_addr
// （host 为通配 0.0.0.0/:: 时换成本机实际 IP，保证可点）。
func terminalURL(id, capability string) string {
	base, _ := publicBase.Load().(string)
	if base == "" {
		if addr := config.Get().ListenAddr; addr != "" {
			base = "http://" + urlHostPort(addr)
		}
	}
	if base == "" {
		return ""
	}
	return base + PathPrefix() + "/view/terminal/" + id + "#key=" + capability
}

// urlHostPort 把 listen_addr 归一为可访问的 host:port：通配 host 换成本机 IP，其余原样返回。
func urlHostPort(listenAddr string) string {
	host, port, err := net.SplitHostPort(listenAddr)
	if err != nil {
		return listenAddr // 非 host:port 形态，原样返回
	}
	switch host {
	case "", "0.0.0.0", "::", "[::]":
		if ip := localIP(); ip != "" {
			host = ip
		}
	}
	return net.JoinHostPort(host, port)
}

// ReachableHostPort 由监听地址推导出"兄弟节点可直连的本机地址"，供分布式部署自动确定属主节点 token，
// 免去每实例配不同地址：把 listen_addr 里的通配 host（空/0.0.0.0/::）替换为进程自动探测到的本机 IP，
// 其余（如显式 IP 或 127.0.0.1）原样返回。这样所有实例可共用同一份 `listen_addr = "0.0.0.0:<port>"` 配置，
// 每个进程各自解析出自己的可达地址。跨 NAT/需对外映射地址时，仍可用 SetSelfAddr 显式覆盖。
func ReachableHostPort(listenAddr string) string { return urlHostPort(listenAddr) }

// localIP 纯本地探测本机首选 IPv4：枚举已启用、非回环网卡的地址，取第一个全局单播 IPv4。
// 不连接任何外部地址。都拿不到返回空。
func localIP() string {
	ifaces, err := net.Interfaces()
	if err != nil {
		return ""
	}
	for _, ifi := range ifaces {
		if ifi.Flags&net.FlagUp == 0 || ifi.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := ifi.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			ipn, ok := a.(*net.IPNet)
			if !ok {
				continue
			}
			v4 := ipn.IP.To4()
			if v4 != nil && ipn.IP.IsGlobalUnicast() && !ipn.IP.IsLoopback() {
				return v4.String()
			}
		}
	}
	return ""
}

// Open 起持久真 PTY 会话，返回内嵌会话 id 与网页终端地址 terminal_url。
// mode 必须为 local 或 ssh；ssh 模式必须给 host。
//
//	mode=local: 起本地 shell，command 为可选自定义命令（空则默认 shell）
//	mode=ssh:   ssh 到 host 上起 bash，command 忽略
//
// 用 Status 轮询到 idle/ready 后再交互；terminal_url 供人在浏览器观看并可"人工接管"。
// owner 在开会话时绑定（调用方标识，取自 X-MCP-USER），作为只读元信息随会话保存，不参与鉴权。
// open 返回前默认阻塞等待哨兵就绪，最多 openReadyBlockMs：
//   - 就绪：返回 state=idle（可直接交互，无需先轮询 terminal_status）。
//   - 握手失败（首进程就绪前退出 / 哨兵超时）：返回 state=dead，并在 "error" 字段带原因；
//     session_id/terminal_url 仍返回，供调用方 close 或打开网页终端查看。
//   - 超时仍未定：返回 state=loading，调用方继续用 terminal_status 轮询到 idle。
func Open(mode, command, host, owner string) (map[string]string, error) {
	switch mode {
	case "local", "ssh":
	default:
		return nil, fmt.Errorf("invalid mode %q: must be \"local\" or \"ssh\"", mode)
	}
	if mode == "local" && config.Get().DisableLocalMode {
		return nil, fmt.Errorf("local mode is disabled by config (disable_local_mode); use mode=ssh")
	}
	if mode == "ssh" && host == "" {
		return nil, fmt.Errorf("mode=ssh requires a non-empty host")
	}
	if mode == "ssh" && !validSSHHost(host) {
		return nil, fmt.Errorf("invalid ssh host %q: must not start with '-' or contain whitespace/control characters", host)
	}
	hostOrCommand := command
	if mode == "ssh" {
		hostOrCommand = host
	}
	name, args := BuildStartArgs(mode, hostOrCommand)
	return openStarted(host, mode, name, args, owner)
}

// OpenArgv 以宿主给定的 argv 起一个 local 会话（不经 shell 解析，hard 按同一 argv 重开），
// 返回值与 Open 相同。供嵌入宿主用受控程序作会话首进程（如自身二进制的桥接子命令）。
// 它是 Go API 而非 MCP 工具，因此不受 disable_local_mode 约束；argv 的可信由调用方负责。
func OpenArgv(name string, args []string, owner string) (map[string]string, error) {
	if name == "" {
		return nil, fmt.Errorf("OpenArgv requires a non-empty program name")
	}
	n, a := BuildArgvStart(name, args)
	return openStarted("", "local", n, a, owner)
}

// openReadyBlockMs 是 open 同步等待哨兵就绪的最大时长（毫秒）。
const openReadyBlockMs = 10000

// openStarted 生成会话 id 与一次性 capability 并启动会话，返回 Open/OpenArgv 共用的结果。
// 返回前总是阻塞等待握手定局（见 awaitReady），最多 openReadyBlockMs。
func openStarted(host, mode, name string, args []string, owner string) (map[string]string, error) {
	id := newSessionID()
	secret := make([]byte, 32)
	if _, err := rand.Read(secret); err != nil {
		return nil, fmt.Errorf("generate session capability: %w", err)
	}
	capability := base64.RawURLEncoding.EncodeToString(secret)
	if _, err := startSessionTracked(id, host, mode, name, args, owner, capability); err != nil {
		return nil, err
	}
	res := map[string]string{
		"session_id":   id,
		"session_key":  capability,
		"state":        "loading",
		"terminal_url": terminalURL(id, capability),
	}
	awaitReady(id, res)
	return res, nil
}

// awaitReady 阻塞最多 openReadyBlockMs 等会话离开 loading，把最终对外 state 写回 res；
// dead 时附带 "error" 原因。握手在后台 goroutine 跑（见 startSession），这里只轮询其结果，
// 不改动既有异步握手机制。超时仍是 loading，res 原样返回。
func awaitReady(id string, res map[string]string) {
	sess := theStore.get(id)
	if sess == nil {
		return
	}
	deadline := time.Now().Add(openReadyBlockMs * time.Millisecond)
	for time.Now().Before(deadline) {
		if st, errMsg := sess.snapshotStatus(); st != "loading" {
			state, _, _ := computeState(sess)
			res["state"] = state
			if state == "dead" && errMsg != "" {
				res["error"] = errMsg
			}
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// Authorize checks the per-session bearer capability. Possession of the one-time
// session_key issued by Open is the sole authorization; X-MCP-USER is audit-only.
func Authorize(id, capability string) bool {
	return LookupWithCapability(id, capability) != nil
}

// List 列出本实例全部会话及状态快照（容量/状态只读视图）。
func List() []map[string]string {
	if theStore == nil {
		return nil
	}
	var out []map[string]string
	for _, s := range theStore.list() {
		if st, _ := s.snapshotStatus(); st == "closed" {
			continue
		}
		// 与 terminal_status 同源：computeState 把内部 ready 翻译成对外 idle/running，
		// loading/dead 原样返回（含 proc 已退出 → dead 的收敛）。List 不再暴露内部词 "ready"。
		state, _, _ := computeState(s)
		held := "false"
		if s.held() {
			held = "true"
		}
		out = append(out, map[string]string{
			"session_id":   s.ID,
			"owner":        s.Owner,
			"host":         s.Host,
			"status":       state,
			"idle_seconds": strconv.Itoa(int(s.idleSince().Seconds())),
			"held":         held,
		})
	}
	return out
}
