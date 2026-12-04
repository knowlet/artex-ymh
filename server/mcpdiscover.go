package server

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"net"
	"os/exec"
	"time"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/mcphttp"
	"github.com/Autumn-27/norma/mcp"
	actool "github.com/Autumn-27/norma/tool"
)

// mcpClient is the shared surface of a connected MCP server (stdio, Streamable HTTP,
// or legacy SSE),
// so tools/list and cleanup are handled uniformly regardless of transport.
type mcpClient interface {
	Tools(context.Context) ([]actool.CoreTool, error)
	Close() error
}

// connectMCP dials one MCP server per its transport. Callers must Close the client.
func connectMCP(ctx context.Context, m *db.MCPServer) (mcpClient, error) {
	switch m.Transport {
	case "stdio":
		if m.Command == "" {
			return nil, fmt.Errorf("stdio 传输缺少命令")
		}
		return mcp.NewStdioClient(ctx, m.Name, m.Command, mcpChildEnv(jsonStrMap(m.Env)), jsonStrSlice(m.Args)...)
	case "http":
		if m.URL == "" {
			return nil, fmt.Errorf("http 传输缺少 URL")
		}
		// env map doubles as HTTP headers (e.g. Authorization).
		return mcphttp.New(ctx, m.Name, m.URL, jsonStrMap(m.Env), m.Insecure)
	case "sse":
		if m.URL == "" {
			return nil, fmt.Errorf("sse 传输缺少 URL")
		}
		return mcphttp.NewSSE(ctx, m.Name, m.URL, jsonStrMap(m.Env), m.Insecure)
	default:
		return nil, fmt.Errorf("未知传输方式 %q", m.Transport)
	}
}

// discoverAndCacheMCP connects to one MCP, lists its tools, and persists the tool
// names to mcp_tools_cache so the UI shows them without a live connection.
func (s *Server) discoverAndCacheMCP(ctx context.Context, m *db.MCPServer) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	current, err := s.m.pg.MCPConfigCurrent(ctx, m.ID, m.Revision)
	if err != nil {
		return errors.New("无法读取 MCP 检查配置，请检查数据库后重试")
	}
	if !current {
		return errMCPCheckSuperseded
	}
	started := time.Now().UTC().Truncate(time.Microsecond)
	phase := "连接"
	cl, err := connectMCP(ctx, m)
	var tools []db.MCPTool
	if err == nil {
		defer cl.Close()
		phase = "读取工具列表"
		var ts []actool.CoreTool
		ts, err = cl.Tools(ctx)
		for _, t := range ts {
			tools = append(tools, db.MCPTool{Name: t.Name(), Description: t.Description()})
		}
	}
	// Stopping the server/request says nothing about the MCP's health. Preserve
	// the last observation, including a successful check canceled before saving.
	if errors.Is(ctx.Err(), context.Canceled) || errors.Is(err, context.Canceled) {
		return context.Canceled
	}
	if ctx.Err() != nil {
		err = ctx.Err()
	}
	health := db.MCPHealth{CheckedAt: time.Now().UTC(), OK: err == nil, LatencyMS: time.Since(started).Milliseconds()}
	var checkErr error
	if err != nil {
		checkErr = mcpCheckError(phase, err)
		health.Error = checkErr.Error()
	}
	// A timed-out probe still needs to publish its timeout, while explicit caller
	// cancellation and server shutdown must interrupt a database lock wait.
	base := s.ctx
	if base == nil {
		base = context.Background()
	}
	saveCtx, cancelSave := context.WithTimeout(base, 5*time.Second)
	defer cancelSave()
	stopCancel := context.AfterFunc(ctx, func() {
		if errors.Is(ctx.Err(), context.Canceled) {
			cancelSave()
		}
	})
	defer stopCancel()
	accepted, saveErr := s.m.pg.SaveMCPDiscovery(saveCtx, m.ID, m.Revision, started, health, tools)
	if saveErr != nil {
		// A database failure must not be described as a failed MCP connection, nor
		// may it leak SQL parameters or remote tool descriptions into the response.
		return errors.New("MCP 检查结果未保存，请检查数据库后重试")
	}
	if !accepted {
		return errMCPCheckSuperseded
	}
	if checkErr == nil {
		log.Printf("[mcp] #%d 检查成功：%d 个工具，%dms", m.ID, len(tools), health.LatencyMS)
	}
	return checkErr
}

var errMCPCheckSuperseded = errors.New("MCP 配置或检查结果已更新，请重新检查")

// mcpCheckError deliberately reports only local categories. MCP errors can carry
// arbitrary response bodies, URLs, arguments, headers and credential values;
// substring redaction cannot safely enumerate every encoding of those secrets.
func mcpCheckError(phase string, cause error) error {
	var executable *exec.Error
	var pathError *fs.PathError
	var network net.Error
	switch {
	case errors.Is(cause, context.DeadlineExceeded), errors.As(cause, &network) && network.Timeout():
		return fmt.Errorf("MCP %s超时，请检查服务状态与网络", phase)
	case errors.As(cause, &executable), errors.As(cause, &pathError):
		return errors.New("MCP 本地命令无法启动，请检查命令路径、安装状态与执行权限")
	default:
		return fmt.Errorf("MCP %s失败，请检查服务地址、认证与传输配置", phase)
	}
}

// checkMCPHealthOnStartup checks every enabled server, including cached ones.
// Checks are sequential and bounded, run asynchronously, and stop on shutdown.
// Cached tool names alone never imply a working connection.
func (s *Server) checkMCPHealthOnStartup() {
	servers, err := s.m.pg.ListMCP()
	if err != nil {
		log.Printf("[mcp] 启动检查: 无法读取服务器配置")
		return
	}
	for _, m := range servers {
		if s.ctx.Err() != nil {
			return
		}
		if !m.Enabled {
			continue
		}
		ctx, cancel := context.WithTimeout(s.ctx, 90*time.Second)
		if err := s.discoverAndCacheMCP(ctx, m); err != nil {
			log.Printf("[mcp] #%d 启动检查: %v", m.ID, err)
		}
		cancel()
	}
}
