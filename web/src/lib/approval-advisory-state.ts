export interface AdvisoryResult {
  risk: "low" | "medium" | "high" | "critical" | "unknown";
  summary: string;
  consequences: string;
  recommendation: "consider_approval" | "consider_denial" | "needs_investigation";
  suggestions: string[];
}

export interface AdvisoryChoice {
  choice: string;
  probabilities: Record<string, number>;
  confidence?: number;
}

export interface AdvisoryDecision {
  model: string;
  risk: AdvisoryChoice;
  recommendation: AdvisoryChoice;
}

export interface AdvisoryResponse {
  pending_id: number;
  approval_status: string;
  advisory_only: true;
  current: boolean;
  auto_enabled?: boolean;
  auto_cancelled?: boolean;
  auto_queued?: boolean;
  auto_meta?: { attempts?: number; next_retry_at?: string | null; last_error?: string };
  assessment: {
    state: "running" | "succeeded" | "failed" | "stale";
    trigger?: "manual" | "auto";
    fingerprint: string;
    profile_id: number;
    provider?: "llm" | "system_one";
    model: string;
    decision?: AdvisoryDecision | null;
    started_at: string;
    finished_at?: string | null;
    lease_until: string;
    error_code?: string;
    result?: AdvisoryResult | null;
  } | null;
}

// Both the row and response must still describe this pending request. A saved
// historical answer, even one recommending approval, never enables a decision.
export function advisoryIsCurrent(data: AdvisoryResponse | null, id: number, status: string): boolean {
  return Boolean(
    data?.pending_id === id &&
      status === "pending" &&
      data.approval_status === "pending" &&
      data.current &&
      data.assessment?.state === "succeeded" &&
      data.assessment.result,
  );
}

export function advisoryIsRunning(data: AdvisoryResponse | null, id: number, now = Date.now()): boolean {
  if (data?.pending_id !== id || data.assessment?.state !== "running") return false;
  const expiry = Date.parse(data.assessment.lease_until);
  return Number.isFinite(expiry) && expiry > now;
}
