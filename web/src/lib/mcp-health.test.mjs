import assert from "node:assert/strict";
import test from "node:test";
import { mcpHealthSummary } from "./mcp-health.ts";

test("a cached tool list cannot imply an available MCP", () => {
  assert.equal(mcpHealthSummary({ enabled: true, tools: ["cached"] }).label, "尚未檢查");
});

test("disabled configuration overrides a previously successful check", () => {
  assert.equal(mcpHealthSummary({ enabled: false, health: { ok: true } }).label, "已停用");
});

test("a successful check is a past observation, including zero-tool servers", () => {
  assert.deepEqual(mcpHealthSummary({ enabled: true, health: { ok: true, tool_count: 0 } }), {
    label: "上次檢查成功", variant: "outline",
  });
});

test("a failed check remains visible even when cached tools survive", () => {
  assert.deepEqual(mcpHealthSummary({ enabled: true, tools: ["cached"], health: { ok: false } }), {
    label: "上次檢查失敗", variant: "destructive",
  });
});
