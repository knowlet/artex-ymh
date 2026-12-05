// Cohorts are grouped by the finding timestamp in browser-local calendar days.
// Only "fixed" counts as repaired; a dismissal or risk acceptance is not a fix.
// This is a snapshot of current statuses, not historical closure events.
/**
 * @param {readonly {ts: string, status: string}[]} findings
 * @param {7 | 14 | 30} days
 * @param {number} snapshotAt
 */
export function buildFindingTrend(findings, days, snapshotAt) {
  const dayKey = (date) =>
    [date.getFullYear(), String(date.getMonth() + 1).padStart(2, "0"), String(date.getDate()).padStart(2, "0")].join("-");
  const today = new Date(snapshotAt);
  today.setHours(0, 0, 0, 0);
  const buckets = Array.from({ length: days }, (_, index) => {
    const date = new Date(today);
    date.setDate(today.getDate() - days + 1 + index);
    const key = dayKey(date);
    return { key, label: key.slice(5).replace("-", "/"), fixed: 0, otherClosed: 0, unresolved: 0 };
  });
  const byKey = new Map(buckets.map((bucket) => [bucket.key, bucket]));
  const otherClosed = new Set(["resolved", "false_positive", "ignored", "duplicate", "risk_accepted"]);
  for (const finding of findings) {
    const ts = Date.parse(finding.ts);
    if (!Number.isFinite(ts) || ts > snapshotAt) continue;
    const bucket = byKey.get(dayKey(new Date(ts)));
    if (!bucket) continue;
    if (finding.status === "fixed") bucket.fixed++;
    else if (otherClosed.has(finding.status)) bucket.otherClosed++;
    else bucket.unresolved++;
  }
  const summary = buckets.reduce(
    (sum, bucket) => ({
      fixed: sum.fixed + bucket.fixed,
      otherClosed: sum.otherClosed + bucket.otherClosed,
      unresolved: sum.unresolved + bucket.unresolved,
    }),
    { fixed: 0, otherClosed: 0, unresolved: 0 },
  );
  return { buckets, summary, total: summary.fixed + summary.otherClosed + summary.unresolved };
}
