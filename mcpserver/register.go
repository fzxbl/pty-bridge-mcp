package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"reflect"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/fzxbl/terminal-mcp/internal/audit"
)

// Options 控制 RegisterToolsWith 如何注册 terminal_* 工具。零值等同于 RegisterTools。
type Options struct {
	// AddTool 非 nil 时，每个工具都交给它注册，而不是直接加到 server 上。
	// 用于接入有自己注册入口的宿主框架（如需登记 labels 做 token 准入的框架）。
	// t 带完整的 Name、Description、InputSchema、OutputSchema；h 自行完成参数解码、
	// 结构化输出与错误回传，宿主只需原样转交（如 server.AddTool(t, h)）。
	// 参数的 schema 校验由宿主的注册入口负责（SDK 的泛型 AddTool 会做）。
	AddTool func(t *mcp.Tool, h mcp.ToolHandler)
	// DisableLocal 为 true 时，terminal_open 只接受 mode=ssh：schema 不含 command，
	// mode=local 返回工具错误。宿主仍可经 OpenCommand 以受控程序开 local 会话。
	DisableLocal bool
}

// RegisterToolsWith 与 RegisterTools 相同，但按 opts 注册。须先调用 Init。
// auditWriter 接收 JSON 审计日志（nil 丢弃）。
func RegisterToolsWith(server *mcp.Server, auditWriter io.Writer, opts Options) {
	registerTools(server, audit.New(discardIfNil(auditWriter)), opts)
}

// addTool 按 opts 注册单个工具：未注入 AddTool 时走 SDK 泛型 AddTool（行为与历史一致）；
// 注入时补齐与 SDK 推断一致的 schema，并把强类型 handler 包成 mcp.ToolHandler 交给宿主。
func addTool[In, Out any](server *mcp.Server, o Options, t *mcp.Tool, h mcp.ToolHandlerFor[In, Out]) {
	if o.AddTool == nil {
		mcp.AddTool(server, t, h)
		return
	}
	tt := *t
	tt.InputSchema = mustSchema[In]()
	tt.OutputSchema = mustSchema[Out]()
	o.AddTool(&tt, rawHandler(h))
}

// mustSchema 以与 SDK 相同的方式（jsonschema.ForType + 空 ForOptions）推断 schema。
// 推断失败属于编程错误（工具入参/出参类型写错），与 SDK 注册时 panic 的语义一致。
func mustSchema[T any]() *jsonschema.Schema {
	rt := reflect.TypeFor[T]()
	if rt.Kind() == reflect.Pointer {
		rt = rt.Elem()
	}
	s, err := jsonschema.ForType(rt, &jsonschema.ForOptions{})
	if err != nil {
		panic(fmt.Sprintf("terminal-mcp: schema for %v: %v", rt, err))
	}
	return s
}

// rawHandler 把强类型 handler 包成 mcp.ToolHandler，结果形态与 SDK 泛型 AddTool 一致：
// 参数解码失败或 handler 返回 error → IsError 结果；成功 → structuredContent 为输出 JSON，
// Content 为空时补一条同内容的 TextContent。
func rawHandler[In, Out any](h mcp.ToolHandlerFor[In, Out]) mcp.ToolHandler {
	return func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		var in In
		if req != nil && req.Params != nil && len(req.Params.Arguments) > 0 {
			if err := json.Unmarshal(req.Params.Arguments, &in); err != nil {
				return toolError(fmt.Errorf("invalid arguments: %w", err)), nil
			}
		}
		res, out, err := h(ctx, req, in)
		if err != nil {
			return toolError(err), nil
		}
		if res == nil {
			res = &mcp.CallToolResult{}
		}
		b, err := json.Marshal(out)
		if err != nil {
			return nil, fmt.Errorf("marshaling output: %w", err)
		}
		res.StructuredContent = json.RawMessage(b)
		if res.Content == nil {
			res.Content = []mcp.Content{&mcp.TextContent{Text: string(b)}}
		}
		return res, nil
	}
}

func toolError(err error) *mcp.CallToolResult {
	var r mcp.CallToolResult
	r.SetError(err)
	return &r
}
