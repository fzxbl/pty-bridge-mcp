# Embedding terminal-mcp as a library

**English** | [简体中文](EMBEDDING.zh-CN.md)

This guide covers running terminal-mcp **inside your own Go service** so its
`terminal_*` tools live on the **same MCP server / same `/mcp` endpoint** as your
other tools (a single-server setup), plus the full public API reference.

If you just want to run it as a standalone MCP server, you don't need any of this —
see the README's Quick start.

- Module: `github.com/fzxbl/terminal-mcp`
- Public package: `github.com/fzxbl/terminal-mcp/mcpserver`
- Requires the official MCP Go SDK: `github.com/modelcontextprotocol/go-sdk`
  (terminal-mcp is built on it, so registering onto your own `*mcp.Server` works directly).

```bash
go get github.com/fzxbl/terminal-mcp
```

## Public API (`mcpserver`)

| Function | Purpose |
| --- | --- |
| `Init(configPath string)` | Load config (`""` = defaults) and initialize the session pool. Call once at startup, before anything else. |
| `RegisterTools(server *mcp.Server, auditWriter io.Writer)` | Register all `terminal_*` tools onto your official-SDK server. `auditWriter` may be `nil` (no audit; e.g. when the host already logs tool calls). |
| `RegisterToolsWith(server *mcp.Server, auditWriter io.Writer, opts Options)` | Like `RegisterTools`, but driven by `Options`: when `AddTool` is set, each tool is handed to the host for registration (for frameworks with their own registration entry point — see "Hosts with their own tool registry"); when `DisableLocal` is true, `terminal_open` only accepts `mode=ssh` and its schema has no `command`. The zero value `Options{}` behaves exactly like `RegisterTools`. |
| `OpenCommand(name string, args []string, owner string) (map[string]string, error)` | Let the host open a PTY session running a controlled program; returns the same map as `terminal_open`. argv is not parsed by a shell, and `terminal_control(hard)` reopens with the same argv. It is a Go API, not an MCP tool, and is **not** subject to `disable_local_mode` / `DisableLocal` (see "Host-opened sessions"). |
| `SetPublicBaseURL(base string)` | Set the outward entry used to build `terminal_url`, e.g. `https://mcp.example.com`. The mount prefix belongs solely to `MountWebTerminal`. **A domain or VIP is fine**: the mounted web terminal carries its owner in the path, so any node receiving the request reverse-proxies it to the owner. A trailing `/` is trimmed; a missing scheme defaults to `http://`. Empty restores the `listen_addr`-based default. Concurrency-safe. |
| `SetSelfAddr(hostPort string)` | Set this node's **directly dialable** `host:port`. It is encoded into `session_id` and used only for node-to-node forwarding — never in outward text. Defaults to a value derived from `listen_addr` (a wildcard host resolves to the machine IP). Orthogonal to `SetPublicBaseURL`; call order is irrelevant. |
| `WithSessionRouting(next http.Handler) http.Handler` | Wrap the **MCP handler**: when the `session_id` in a `tools/call` belongs to another node, the whole request is proxied there. |
| `MountWebTerminal(prefix string, mount func(pattern string, h http.Handler)) error` | Mount the complete web terminal at `<prefix>/view/terminal/`; this is the only web-terminal entry point. It derives the route, `terminal_url` prefix, and owner routing from `prefix`. |
| `SetToolDescriptions(over map[string]string)` | Override the model-facing tool descriptions by tool name (keys like `terminal_open`). Call before `RegisterTools`/`NewHTTPHandler`. Empty-string entries are ignored; `nil` clears. Precedence: programmatic > config `tool_descriptions` > built-in default. Concurrency-safe. |
| `StartIdleGC(ctx context.Context)` | Start the idle-session GC + transcript-sweep goroutine. Cancel `ctx` to stop and reclaim all sessions. |
| `Shutdown()` | Close all sessions and reclaim child process groups (idempotent). |
| `NewHTTPHandler(auditWriter io.Writer) http.Handler` | All-in-one handler that mounts BOTH `/mcp` and `/view/terminal/`. Use it only if you want terminal-mcp to own its own `/mcp` (not the shared-server case). |

## Pattern A — share one `/mcp` with your own tools (recommended)

Register terminal tools onto your existing server, and mount the web terminal
handler separately:

```go
package main

import (
    "context"
    "log"
    "net/http"

    "github.com/modelcontextprotocol/go-sdk/mcp"
    "github.com/fzxbl/terminal-mcp/mcpserver"
)

func main() {
    // 1) Load config + session pool ("" = defaults)
    mcpserver.Init("config.toml")

    // 2) Outward entry for terminal_url: it is a link a human clicks, so use your
    //    single entry point (domain/VIP is fine), without the mount prefix.
    //    The node-to-node dial address (SetSelfAddr) is unrelated and auto-detected
    //    from listen_addr.
    mcpserver.SetPublicBaseURL("https://mcp.example.com")

    // 3) Session idle-GC / transcript cleanup lifecycle
    ctx, cancel := context.WithCancel(context.Background())
    defer cancel()
    mcpserver.StartIdleGC(ctx)
    defer mcpserver.Shutdown()

    // 4) Your own MCP server, shared by your tools and terminal-mcp's
    server := mcp.NewServer(&mcp.Implementation{Name: "my-app", Version: "1.0.0"}, nil)
    // ... register your own tools onto `server` here ...
    mcpserver.RegisterTools(server, nil) // terminal_* tools

    // 5) Routing: mount the MCP endpoint and web terminal under one prefix.
    mux := http.NewServeMux()
    mcpHandler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, nil)
    mux.Handle("/mcp", mcpserver.WithSessionRouting(mcpHandler))
    if err := mcpserver.MountWebTerminal("/mcp", func(pattern string, h http.Handler) {
        mux.Handle(pattern, h)
    }); err != nil {
        log.Fatal(err)
    }
    log.Fatal(http.ListenAndServe(":8080", mux))
}
```

## Pattern B — standalone all-in-one handler

If terminal-mcp can own its own `/mcp`:

```go
mcpserver.Init("config.toml")
mcpserver.StartIdleGC(context.Background())
h := mcpserver.NewHTTPHandler(nil) // mounts /mcp and /view/terminal/
log.Fatal(http.ListenAndServe(":8900", h))
```

## Path conventions (what you can change, what's fixed)

- **`/mcp`** — you choose. `RegisterTools` only registers tools onto the
  `*mcp.Server`; it has nothing to do with the HTTP path. Mount your server's
  streamable handler at any path.
- **web terminal** — mount it only through `MountWebTerminal(prefix, mount)`. It
  registers `<prefix>/view/terminal/`, and derives the web frontend path,
  `terminal_url`, and multi-node owner routing from the same `prefix`.
- **outward entry** — set via `SetPublicBaseURL` (used to build `terminal_url`); a domain
  or VIP is fine and it does **not** affect the path prefix.
- **node dial address** — set via `SetSelfAddr` (node-to-node forwarding only);
  auto-detected by default. The two never affect each other.

## Hosts with their own tool registry (`RegisterToolsWith`)

Some host frameworks require tools to be registered through their own entry point (e.g. to
record labels used for token admission) and reject tools added directly with `mcp.AddTool`.
Use `Options.AddTool` to hand registration to the host: terminal-mcp passes a `*mcp.Tool` with
complete Name/Description/InputSchema/OutputSchema and an `mcp.ToolHandler` that does its own
decoding, structured output and error reporting, so the host just forwards it. With
mcp-toolify:

```go
mcpserver.RegisterToolsWith(s, auditWriter, mcpserver.Options{
    DisableLocal: true, // expose ssh only; the host's own controlled sessions use OpenCommand
    AddTool: func(t *mcp.Tool, h mcp.ToolHandler) {
        toolify.AddTool(s, t, func(ctx context.Context, req *mcp.CallToolRequest, _ map[string]any) (*mcp.CallToolResult, any, error) {
            r, err := h(ctx, req)
            return r, nil, err
        }, "terminal", map[string]string{"capability": "write", "risk": "high"})
    },
})
```

The host's generic `AddTool` validates arguments against the provided InputSchema; the
terminal-mcp handler reads `req.Params.Arguments` itself, so the adapter ignores the decoded map.

## Host-opened sessions (`OpenCommand`)

When the host wants a **controlled program** as the session's first process (e.g. a bridge
subcommand of its own binary that connects the PTY to a remote terminal WebSocket) without
exposing arbitrary local commands, open the session with `OpenCommand` and turn off the public
local mode with `DisableLocal`. The resulting session is identical to one from `terminal_open`:
callers use the returned `session_id`/`session_key` with `terminal_status`/`terminal_send`/…,
and the web terminal and cross-node routing work as usual.

Security boundary: `OpenCommand` does no filtering; the host is responsible for the argv. Never
splice unvalidated external input into the program name; pass external input only as separate
argv elements (no shell parsing, no re-expansion).

## Authorization (important)

`terminal_send`, `terminal_control`, `terminal_open` execute arbitrary commands.
When embedding behind an authenticating host, make sure your authorization layer
treats these as **high-risk / write** operations. terminal-mcp itself does not
enforce per-user authorization — that's the host's responsibility. Registering the
tools onto a server that has no auth means anyone reaching `/mcp` gets shell access.

If your host derives risk from a static registry (rather than reading it off the
tool), you must register the terminal tools' risk explicitly, e.g.:

- `terminal_open` / `terminal_send` / `terminal_control` → write, high
- `terminal_close` → write, medium
- `terminal_output` / `terminal_status` / `terminal_list` → read, low

## Configuration reference

Passed to `Init(configPath)`; TOML. All fields optional (sensible defaults).

| Key | Default | Meaning |
| --- | --- | --- |
| `listen_addr` | `127.0.0.1:8900` | Bind address (standalone / `NewHTTPHandler`). When embedded, set the outward entry via `SetPublicBaseURL` and the dial address via `SetSelfAddr`. |
| `data_dir` | `./data` | Base dir for session transcripts (the `.raw` logs). |
| `default_shell` | `bash` | Command for `mode=local` when none is given. |
| `ssh_user` | (empty) | Required for `mode=ssh`. |
| `ssh_opts` | `-tt -o LogLevel=error -o StrictHostKeyChecking=accept-new -o ConnectTimeout=4` | Preset SSH options; keep `-tt`. `accept-new` is trust-on-first-use (TOFU): it stores the first-seen key in the normal `known_hosts` file and rejects changed keys. For high-assurance environments, pre-provision trusted host keys and use `StrictHostKeyChecking=yes`. |
| `shell_switch_commands` | `ssh, su, sudo -i, sudo su, docker exec, kubectl exec, nsenter, chroot` | Commands that trigger sentinel auto re-arm after switching shell. Append your own (e.g. a container-enter command). |
| `auto_rearm` | `true` | Auto re-arm the sentinel after a shell switch. `false` = manual `terminal_control(rearm)` only. |
| `tool_descriptions` | (empty) | TOML table (`[tool_descriptions]`, keys like `terminal_open`) overriding the model-facing tool descriptions. Missing/empty entries keep the built-in default. Can also be overridden programmatically via `SetToolDescriptions` (higher precedence). |
| `disable_local_mode` | `false` | Optional hardening, off by default. When `true`, reject `mode=local` (do not expose the MCP host's local shell); only ssh sessions are allowed. |
| `ssh_login_prologue` | (empty) | Optional. A command run in the local shell before ssh, typically for auth login (when the credential must share the ssh session). Chain multiple with `&&` — the whole thing is wrapped in `sh -c '{...} && exec ssh'`, so on success `exec` replaces the process (no local shell left) and on failure it short-circuits and exits; neither escapes to a local shell. Empty = ssh directly. |
| `max_sessions` | `2` | Concurrent session cap. |
| `idle_ttl_minutes` | `30` | Idle session GC timeout. |
| `transcript_retention_days` | `7` | How long `.raw` transcripts are kept. |
| `max_buffer_bytes` | `8388608` (8 MiB) | In-memory tail-cache cap per session. The full session output is an append-only `.raw` log on disk (source of truth); memory keeps only the last this-many bytes and older bytes are read back from disk on demand. Bounds memory against runaway streaming output. |
| `exec_output_max_bytes` | `1048576` (1 MiB) | Per-call return cap for `terminal_send`/`terminal_output`. Larger results include an `output_ref`; inspect the fixed snapshot with `terminal_explore(op=stat|grep|read)`. |
| `log_dir` | `log` | Audit + runtime log directory. |
| `log_rotate` | `daily` | `daily` or `hourly` (time-based, not size-based). |
| `log_max_age_days` | `30` | Rotated-log retention. |
| `audit_log` | (empty) | Audit log filename prefix (empty = `audit`). |

See `config.example_en.toml` (or `config.example_zh.toml`) for a copy-paste starting point.
