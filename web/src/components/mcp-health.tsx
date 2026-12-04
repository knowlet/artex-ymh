import { Badge } from "@/components/ui/badge";
import { mcpHealthSummary } from "@/lib/mcp-health";
import type { MCPServer } from "@/lib/types";

export function MCPHealthStatus({ server }: { server: MCPServer }) {
  const summary = mcpHealthSummary(server);
  const health = server.health;
  return (
    <div className="grid gap-1 text-xs" aria-live="polite">
      <Badge variant={summary.variant}>{summary.label}</Badge>
      {health && (
        <>
          <span className="text-muted-foreground">
            <time dateTime={health.checked_at}>{new Date(health.checked_at).toLocaleString()}</time>
            {` · ${health.latency_ms} ms`}
            {health.ok && ` · ${health.tool_count} 個工具`}
          </span>
          {!health.ok && health.error && (
            <p className="text-destructive break-words">{health.error}</p>
          )}
        </>
      )}
    </div>
  );
}
