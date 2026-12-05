import assert from "node:assert/strict";
import test from "node:test";

import { buildFindingTrend } from "./finding-remediation-trend.mjs";

const snapshot = new Date(2026, 11, 5, 12).getTime();
const record = (day, status) => ({ ts: new Date(2026, 11, day, 8).toISOString(), status });

test("a seven-day local calendar window includes zero-count days and excludes out-of-window data", () => {
  const trend = buildFindingTrend([record(-1, "fixed"), record(-2, "fixed"), record(5, "pending")], 7, snapshot);
  assert.equal(trend.buckets.length, 7);
  assert.equal(trend.buckets[0].key, "2026-11-29");
  assert.equal(trend.buckets[6].key, "2026-12-05");
  assert.equal(trend.buckets[0].fixed, 1);
  assert.equal(trend.buckets[1].fixed, 0);
  assert.equal(trend.total, 2);
});

test("only fixed is repaired; other closures and unknown statuses stay distinct", () => {
  const statuses = ["fixed", "resolved", "false_positive", "ignored", "duplicate", "risk_accepted",
    "pending", "in_progress", "confirmed", "unknown"];
  const trend = buildFindingTrend(statuses.map((status) => record(5, status)), 7, snapshot);
  assert.deepEqual(trend.summary, { fixed: 1, otherClosed: 5, unresolved: 4 });
  assert.equal(trend.total, 10);
});

test("invalid and future timestamps do not inflate the current snapshot", () => {
  const trend = buildFindingTrend([
    { ts: "invalid", status: "fixed" },
    { ts: new Date(snapshot + 1).toISOString(), status: "fixed" },
    { ts: new Date(snapshot).toISOString(), status: "fixed" },
    record(6, "fixed"),
  ], 7, snapshot);
  assert.equal(trend.total, 1);
});

test("14 and 30 day windows cross month boundaries without mutation", () => {
  const row = Object.freeze(record(-8, "fixed"));
  const rows = Object.freeze([row]);
  assert.equal(buildFindingTrend(rows, 7, snapshot).total, 0);
  assert.equal(buildFindingTrend(rows, 14, snapshot).total, 1);
  const trend = buildFindingTrend(rows, 30, snapshot);
  assert.equal(trend.buckets.length, 30);
  assert.equal(trend.total, 1);
});
