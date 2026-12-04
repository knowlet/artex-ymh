import type { MCPServer } from "./types";

// Tool names are a cache. A successful observation is explicitly labeled as a
// past check and must never turn a disabled or unchecked server into "online".
export function mcpHealthSummary(server: Pick<MCPServer, "enabled" | "health">) {
  if (!server.enabled) return { label: "已停用", variant: "secondary" as const };
  if (!server.health) return { label: "尚未檢查", variant: "outline" as const };
  if (server.health.ok) return { label: "上次檢查成功", variant: "outline" as const };
  return { label: "上次檢查失敗", variant: "destructive" as const };
}
