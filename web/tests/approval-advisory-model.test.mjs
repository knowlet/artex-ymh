import assert from "node:assert/strict";
import { test } from "node:test";
import {
  advisoryModelUpdate,
  DEFAULT_ADVISORY_MODEL,
  SYSTEM_ONE_CONSOLE_ENDPOINT,
} from "../src/lib/approval-advisory-model-state.ts";
import { advisoryIsCurrent } from "../src/lib/approval-advisory-state.ts";

const configured = { ...DEFAULT_ADVISORY_MODEL, provider: "system_one", api_key_set: true };

test("blank key retains credentials without echoing a credential placeholder", () => {
  const request = advisoryModelUpdate(configured, configured, "  ", false);
  assert.deepEqual(request, {
    provider: "system_one",
    endpoint: configured.endpoint,
    model: configured.model,
  });
  assert.equal("api_key_set" in request, false);
  assert.equal("api_key" in request, false);
});

test("changing the destination cannot silently reuse a saved API key", () => {
  const changed = { ...configured, endpoint: SYSTEM_ONE_CONSOLE_ENDPOINT };
  assert.throws(() => advisoryModelUpdate(changed, configured, "", false), /重新輸入/);
  assert.equal(advisoryModelUpdate(changed, configured, " new-key ", false).api_key, "new-key");
});

test("System One requires a key while switching back to LLM can explicitly clear it", () => {
  assert.throws(() => advisoryModelUpdate(configured, DEFAULT_ADVISORY_MODEL, "", false), /API Key/);
  assert.throws(() => advisoryModelUpdate(configured, configured, "", true), /API Key/);
  const request = advisoryModelUpdate({ ...configured, provider: "llm" }, configured, "", true);
  assert.equal(request.clear_api_key, true);
  assert.equal("api_key" in request, false);
  const rotated = advisoryModelUpdate(configured, configured, "replacement", true);
  assert.equal(rotated.api_key, "replacement");
  assert.equal("clear_api_key" in rotated, false);
});

test("classification probabilities alone never produce a current approval advisory", () => {
  const response = {
    pending_id: 1,
    approval_status: "pending",
    advisory_only: true,
    current: true,
    assessment: {
      state: "succeeded",
      provider: "system_one",
      model: "jev-1.14",
      decision: {
        model: "jev-1.14.0",
        recommendation: { choice: "consider_approval", confidence: 1, probabilities: { consider_approval: 1 } },
      },
    },
  };
  assert.equal(advisoryIsCurrent(response, 1, "pending"), false);
  assert.equal(advisoryIsCurrent(response, 1, "allowed"), false);
});
