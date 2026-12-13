package guard

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net"
	"net/url"
	"strings"

	"github.com/Autumn-27/artex/intercept"
	"github.com/Autumn-27/norma/hook"
)

// RoEConfig wires the RoE authorization-scope check (F5 / AUDIT-REPORT H2) into
// the PreToolUse chain. All fields are optional; a nil Scope disables the check
// entirely (保持现状语义).
type RoEConfig struct {
	// Mode returns the enforcement mode from settings 键 roe_enforcement:
	// "off" | "warn" | "strict". 空/未知值按 warn(默认)。
	Mode func() string
	// Scope returns the task's registered scope rules; server 装配时从
	// db task_scope 拉取。strict 模式要求外部交互前明确登记范围。
	Scope func(taskID int64) []ScopeRule
	// TaskIDOf extracts the task id from the hook ctx (server 注入
	// agent.RunInfoFrom;guard 不反向依赖 agent 包)。nil → 0 → Unknown。
	TaskIDOf func(ctx context.Context) int64
}

// SetRoE installs the RoE scope check. Zero RoEConfig disables it.
func (g *Guard) SetRoE(cfg RoEConfig) {
	g.mu.Lock()
	g.roe = cfg
	g.mu.Unlock()
}

// AuthorizeInsecureTLS requires a positive match against a task's registered
// host/network scope. Unlike ordinary RoE checks, warn/off, unknown scope and
// the local-host convenience exemption cannot authorize a TLS exception. The
// caller checks every requested/redirected URL before making a connection.
func (g *Guard) AuthorizeInsecureTLS(ctx context.Context, host string) error {
	matcher, err := g.insecureTLSScope(ctx)
	if err != nil {
		return err
	}
	if matcher.Check(host) != ScopeIn {
		return fmt.Errorf("insecure_skip_verify denied: host %q is not in the task's explicitly registered scope", host)
	}
	g.record("WebFetch", "allow", "explicit in-scope TLS certificate verification exception", host)
	return nil
}

// AuthorizeInsecureTLSAddress also checks the resolved destination before the
// caller dials that exact IP. Domain scope continues to authorize ordinary
// public/private target addresses; it cannot implicitly authorize loopback,
// link-local, unspecified, multicast or other non-unicast destinations. Those
// need an independently registered IP/CIDR rule, even when DNS names are scoped.
func (g *Guard) AuthorizeInsecureTLSAddress(ctx context.Context, host string, ip net.IP) error {
	matcher, err := g.insecureTLSScope(ctx)
	if err != nil {
		return err
	}
	if matcher.Check(host) != ScopeIn {
		return fmt.Errorf("insecure_skip_verify denied: host %q is not in the task's explicitly registered scope", host)
	}
	if ip == nil {
		return fmt.Errorf("insecure_skip_verify denied: resolved destination has no IP address")
	}
	if !ip.IsGlobalUnicast() && matcher.Check(ip.String()) != ScopeIn {
		return fmt.Errorf("insecure_skip_verify denied: resolved local/non-unicast address %s requires an explicit task IP/CIDR scope rule", ip)
	}
	return nil
}

func (g *Guard) insecureTLSScope(ctx context.Context) (*ScopeMatcher, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if g == nil {
		return nil, fmt.Errorf("insecure_skip_verify requires a task scope guard")
	}
	g.mu.Lock()
	cfg := g.roe
	g.mu.Unlock()
	if cfg.Scope == nil || cfg.TaskIDOf == nil || cfg.TaskIDOf(ctx) <= 0 {
		return nil, fmt.Errorf("insecure_skip_verify requires an explicitly registered task scope")
	}
	matcher := NewScopeMatcher(cfg.Scope(cfg.TaskIDOf(ctx)))
	matcher.AllowLocal = false
	return matcher, nil
}

// roeMode normalizes the configured mode; 默认 warn。
func (c RoEConfig) mode() string {
	if c.Mode == nil {
		return "warn"
	}
	switch strings.ToLower(strings.TrimSpace(c.Mode())) {
	case "off":
		return "off"
	case "strict":
		return "strict"
	default:
		return "warn"
	}
}

// checkRoE is the PreToolUse RoE scope gate: extract interaction targets from
// the tool call and compare them against the task's registered scope. Returns
// stop=true with a hook.Result when the call is gated (strict ask / block).
// Known in-scope targets pass through. Strict mode denies external interactions
// without registered scope and requires approval for opaque destinations within a scoped task.
func (g *Guard) checkRoE(ctx context.Context, ev hook.Event, cmd string) (hook.Result, bool) {
	g.mu.Lock()
	cfg := g.roe
	g.mu.Unlock()
	if cfg.Scope == nil {
		return hook.Result{}, false
	}
	mode := cfg.mode()
	if mode == "off" {
		return hook.Result{}, false
	}
	var taskID int64
	if cfg.TaskIDOf != nil {
		taskID = cfg.TaskIDOf(ctx)
	}
	if taskID <= 0 {
		return hook.Result{}, false // 非任务运行(chat 等),无范围可查 → Unknown → 放行
	}
	rules := cfg.Scope(taskID)
	hosts := roeHosts(ev.ToolName, ev.Input, cmd)
	if mode == "strict" && len(rules) == 0 && (len(hosts) > 0 || unresolvedDestination(ev.ToolName, cmd, hosts)) {
		return g.block(ev.ToolName, systemBlockMessage("RoE 授权范围检查:任务未登记授权范围，禁止外部交互；请联系管理员确认并登记授权范围"), ""), true
	}
	// Extraction is only a heuristic, not proof that a shell command has no destination.
	if len(rules) > 0 && unresolvedDestination(ev.ToolName, cmd, hosts) {
		reason := "RoE 授权范围检查: 无法静态确认此调用的全部目的地，需要人工审批"
		if mode == "strict" {
			return g.roeAsk(ctx, ev, reason)
		}
		g.record(ev.ToolName, "allow", reason, cmd)
	}
	if len(hosts) == 0 {
		return hook.Result{}, false // No extracted target; strict uncertainty was handled above.
	}
	matcher := NewScopeMatcher(rules)
	var out []string
	unknown := false
	for _, h := range hosts {
		switch matcher.Check(h) {
		case ScopeOut:
			out = append(out, h)
		case ScopeUnknown:
			unknown = true
		}
	}
	if len(out) == 0 {
		return hook.Result{}, false // In 或 Unknown → 放行
	}
	if unknown {
		// 部分目标出了已登记范围、部分无规则可依 —— 按 Out 处理已有的违规即可。
		log.Printf("[guard][roe] task %d 部分目标无范围规则可依: %v", taskID, hosts)
	}
	reason := roeMessage(out, rules)
	if mode == "strict" {
		return g.roeAsk(ctx, ev, reason)
	}
	// warn:放行,但写 guard 审计 + 日志。
	g.record(ev.ToolName, "allow", reason, cmd)
	log.Printf("[guard][roe] task %d 范围外目标(warn 放行): %s", taskID, reason)
	return hook.Result{}, false
}

// roeAsk routes a strict-mode out-of-scope call through the same human-approval
// machinery as intercept ask rules; without an interceptor it hard-blocks.
func (g *Guard) roeAsk(ctx context.Context, ev hook.Event, reason string) (hook.Result, bool) {
	if g.interceptor == nil {
		return g.block(ev.ToolName, systemBlockMessage(reason), ""), true
	}
	if ctx.Err() != nil {
		return g.block(ev.ToolName, systemBlockMessage("工作已取消，平台安全管控阻止执行"), ""), true
	}
	dec := intercept.Decision{Action: "ask", RuleName: "内置 RoE 范围强制", Message: reason}
	convID := intercept.ConvIDFromContext(ctx)
	if !g.interceptor.HandleAsk(ctx, convID, dec, ev.ToolName, ev.Input) {
		return g.block(ev.ToolName, systemBlockMessage("RoE 范围外目标，人工审批未通过（用户拒绝或审批超时）"), ""), true
	}
	// 审批通过只豁免 RoE 这一道,其余拦截规则照常评估(不借 RoE 审批绕过 deny 规则)。
	g.interceptor.Log(ctx, convID, dec, ev.ToolName, ev.Input, "allowed")
	return hook.Result{}, false
}

// roeMessage builds the human/agent-facing justification for an out-of-scope
// verdict: 命中的 host、登记的范围规则及人工确认提示。
func roeMessage(out []string, rules []ScopeRule) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "RoE 授权范围检查:目标 %s 不在本任务已登记范围内", strings.Join(out, ", "))
	if len(rules) > 0 {
		parts := make([]string, 0, len(rules))
		for _, r := range rules {
			parts = append(parts, r.Kind+"="+r.Value)
		}
		fmt.Fprintf(&sb, "（登记范围: %s）", strings.Join(parts, ", "))
	}
	sb.WriteString("。请联系管理员核实书面授权与任务范围。")
	return sb.String()
}

// roeHosts returns the interaction targets of a tool call: ExtractHosts over
// the shell surface for Bash 类工具,URL host for WebFetch。
func roeHosts(toolName string, input []byte, cmd string) []string {
	if cmd != "" {
		return ExtractHosts(cmd)
	}
	if toolName == "WebFetch" {
		var in struct {
			URL string `json:"url"`
		}
		if json.Unmarshal(input, &in) == nil && in.URL != "" {
			if u, err := url.Parse(in.URL); err == nil && u.Hostname() != "" {
				return []string{u.Hostname()}
			}
		}
	}
	return nil
}

// unresolvedDestination deliberately favors approval for opaque execution. This
// is a bounded syntax guard, NOT a sandbox, DNS policy, or network egress boundary.
// Warn/off modes retain their semantics.
func unresolvedDestination(tool, cmd string, hosts []string) bool {
	if tool == "WebFetch" {
		return len(hosts) == 0
	}
	switch tool {
	case "Bash", "shell_open", "shell_send", "session_exec":
	default:
		return false
	}
	if strings.TrimSpace(cmd) == "" {
		return false
	}
	if strings.ContainsAny(cmd, "$`\\;|&<>\n\r(){}") {
		return true
	}
	fields := strings.Fields(cmd)
	for _, token := range fields {
		token = strings.Trim(token, "\"'")
		if _, _, err := net.ParseCIDR(token); err == nil {
			return true
		}
		if token == "-iL" || token == "--config" || token == "-K" || strings.HasPrefix(token, "--config=") {
			return true
		}
	}
	// Only a few simple local commands have a no-destination fast path. All
	// interpreters, scripts, wrappers and unfamiliar clients require approval.
	switch fields[0] {
	case "pwd", "ls", "whoami", "id", "uname":
		return false
	}
	return !hostTools[fields[0]] || len(hosts) == 0
}
