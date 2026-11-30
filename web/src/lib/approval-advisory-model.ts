import { http } from "@/lib/api";
import {
  DEFAULT_ADVISORY_MODEL,
  type AdvisoryModelConfig,
  type AdvisoryModelUpdate,
} from "@/lib/approval-advisory-model-state";
import { MOCK } from "@/lib/mock/enabled";

export function getAdvisoryModelConfig(signal?: AbortSignal): Promise<AdvisoryModelConfig> {
  if (MOCK) return Promise.resolve({ ...DEFAULT_ADVISORY_MODEL });
  return http<AdvisoryModelConfig>("/intercept/advisory-model", { signal });
}

export function setAdvisoryModelConfig(config: AdvisoryModelUpdate): Promise<AdvisoryModelConfig> {
  if (MOCK) return Promise.reject(new Error("演示模式不儲存模型設定"));
  return http<AdvisoryModelConfig>("/intercept/advisory-model", { method: "PUT", body: JSON.stringify(config) });
}
