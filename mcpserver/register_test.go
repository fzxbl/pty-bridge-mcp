package mcpserver

import (
	"context"
	"encoding/json"
	"io"
	"sort"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/fzxbl/terminal-mcp/internal/config"
	"github.com/fzxbl/terminal-mcp/internal/session"
)

var allToolNames = []string{
	"terminal_close", "terminal_control", "terminal_explore", "terminal_list",
	"terminal_open", "terminal_output", "terminal_send", "terminal_status",
}

// connectInMemory 把 server 接到一个内存 client，返回 client session。
func connectInMemory(t *testing.T, srv *mcp.Server) *mcp.ClientSession {
	t.Helper()
	ct, st := mcp.NewInMemoryTransports()
	if _, err := srv.Connect(context.Background(), st, nil); err != nil {
		t.Fatal(err)
	}
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "t", Version: "t"}, nil).Connect(context.Background(), ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	return cs
}

func listedTools(t *testing.T, cs *mcp.ClientSession) map[string]*mcp.Tool {
	t.Helper()
	res, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	m := map[string]*mcp.Tool{}
	for _, tl := range res.Tools {
		m[tl.Name] = tl
	}
	return m
}

func schemaJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	// 统一成 map 再编码，消除字段顺序差异。
	var m any
	_ = json.Unmarshal(b, &m)
	b, _ = json.Marshal(m)
	return string(b)
}

func newTestServer() *mcp.Server {
	return mcp.NewServer(&mcp.Implementation{Name: "t", Version: "t"}, nil)
}

// TestRegisterToolsWithInjectedAddTool 验证注入 AddTool 时 8 个工具都交给宿主，且 schema
// 与默认注册路径（SDK 推断）一致。
func TestRegisterToolsWithInjectedAddTool(t *testing.T) {
	config.Load("")
	session.InitStore(10)
	got := map[string]*mcp.Tool{}
	RegisterToolsWith(newTestServer(), io.Discard, Options{AddTool: func(tl *mcp.Tool, h mcp.ToolHandler) {
		if h == nil {
			t.Errorf("%s: nil handler", tl.Name)
		}
		got[tl.Name] = tl
	}})
	var names []string
	for n := range got {
		names = append(names, n)
	}
	sort.Strings(names)
	if strings.Join(names, ",") != strings.Join(allToolNames, ",") {
		t.Fatalf("injected tools = %v, want %v", names, allToolNames)
	}

	def := newTestServer()
	RegisterTools(def, io.Discard)
	want := listedTools(t, connectInMemory(t, def))
	for _, n := range allToolNames {
		if g, w := schemaJSON(t, got[n].InputSchema), schemaJSON(t, want[n].InputSchema); g != w {
			t.Errorf("%s input schema differs:\n got  %s\n want %s", n, g, w)
		}
		if g, w := schemaJSON(t, got[n].OutputSchema), schemaJSON(t, want[n].OutputSchema); g != w {
			t.Errorf("%s output schema differs:\n got  %s\n want %s", n, g, w)
		}
		if got[n].Description != want[n].Description {
			t.Errorf("%s description differs", n)
		}
	}
}

// TestInjectedHandlerReturnsStructuredEnvelope 验证注入路径的 handler 产出与默认路径同形的结果：
// structuredContent 为 Envelope，Content[0] 为同一 JSON 文本。
func TestInjectedHandlerReturnsStructuredEnvelope(t *testing.T) {
	config.Load("")
	session.InitStore(10)
	host := newTestServer()
	RegisterToolsWith(newTestServer(), io.Discard, Options{AddTool: func(tl *mcp.Tool, h mcp.ToolHandler) {
		host.AddTool(tl, h)
	}})
	cs := connectInMemory(t, host)
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{
		Name: "terminal_status", Arguments: map[string]any{"session_id": "x", "session_key": "y"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.IsError {
		t.Fatalf("unexpected tool error: %+v", res.Content)
	}
	b, _ := json.Marshal(res.StructuredContent)
	var env session.Envelope
	if err := json.Unmarshal(b, &env); err != nil || env.State != "dead" {
		t.Fatalf("structured = %s (err %v), want Envelope with state=dead", b, err)
	}
	tc, ok := res.Content[0].(*mcp.TextContent)
	if !ok || schemaJSON(t, json.RawMessage(tc.Text)) != schemaJSON(t, res.StructuredContent) {
		t.Fatalf("Content[0] must be the same JSON as structuredContent, got %+v", res.Content)
	}
	// 非法参数（类型不符）应作为工具错误返回，而不是 panic 或协议错误。
	res, err = cs.CallTool(context.Background(), &mcp.CallToolParams{
		Name: "terminal_status", Arguments: map[string]any{"session_id": 123},
	})
	if err != nil {
		t.Fatalf("bad args must be a tool error, got protocol error %v", err)
	}
	if !res.IsError {
		t.Fatalf("bad args must set IsError, got %+v", res)
	}
}

// TestDisableLocalRejectsLocal 验证 DisableLocal 时 terminal_open 只剩 ssh：schema 无 command，
// mode=local 返回工具错误。
func TestDisableLocalRejectsLocal(t *testing.T) {
	config.Load("")
	session.InitStore(10)
	srv := newTestServer()
	RegisterToolsWith(srv, io.Discard, Options{DisableLocal: true})
	cs := connectInMemory(t, srv)
	open := listedTools(t, cs)["terminal_open"]
	if s := schemaJSON(t, open.InputSchema); strings.Contains(s, `"command"`) {
		t.Fatalf("terminal_open schema must not expose command when DisableLocal: %s", s)
	}
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{
		Name: "terminal_open", Arguments: map[string]any{"mode": "local"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !res.IsError {
		t.Fatalf("mode=local must be rejected, got %+v", res)
	}
	if tc, _ := res.Content[0].(*mcp.TextContent); tc == nil || !strings.Contains(tc.Text, "use mode=ssh") {
		t.Fatalf("rejection text = %q, want it to mention use mode=ssh", contentText(res))
	}
	if n := len(session.List()); n != 0 {
		t.Fatalf("rejected open must not create a session, got %d", n)
	}
}

func contentText(res *mcp.CallToolResult) string {
	var b strings.Builder
	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			b.WriteString(tc.Text)
		}
	}
	return b.String()
}
