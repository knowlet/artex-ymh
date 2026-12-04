export type AdvisoryModelProvider = "llm" | "system_one";

export interface AdvisoryModelConfig {
  provider: AdvisoryModelProvider;
  endpoint: string;
  model: string;
  api_key_set: boolean;
}

export interface AdvisoryModelUpdate {
  provider: AdvisoryModelProvider;
  endpoint: string;
  model: string;
  api_key?: string;
  clear_api_key?: boolean;
}

export const SYSTEM_ONE_GO_ENDPOINT = "https://opencode.ai/inference/go/systemone/v1/systemone";
export const SYSTEM_ONE_CONSOLE_ENDPOINT = "https://opencode.ai/inference/systemone/v1/systemone";
export const SYSTEM_ONE_MODELS = ["jev-1.14", "gemini-decision-1", "gpt-6-luna-decision"] as const;

export const DEFAULT_ADVISORY_MODEL: AdvisoryModelConfig = {
  provider: "llm",
  endpoint: SYSTEM_ONE_GO_ENDPOINT,
  model: SYSTEM_ONE_MODELS[0],
  api_key_set: false,
};

// Never send the key-presence flag back as a credential. Empty key inputs retain
// the saved key; clearing it is an explicit action while using the LLM provider.
export function advisoryModelUpdate(
  config: AdvisoryModelConfig,
  saved: AdvisoryModelConfig,
  apiKey: string,
  clearAPIKey: boolean,
): AdvisoryModelUpdate {
  const endpoint = config.endpoint.trim();
  const model = config.model.trim();
  const key = apiKey.trim();
  if (config.provider === "system_one") {
    if (!endpoint || !model) throw new Error("請填寫 System One API 端點與模型名稱");
    if (!key && (clearAPIKey || !saved.api_key_set)) throw new Error("請填寫 System One API Key");
  }
  if (saved.api_key_set && endpoint !== saved.endpoint.trim() && !key && !clearAPIKey) {
    throw new Error("變更 API 端點時，請重新輸入該端點的 API Key");
  }
  return {
    provider: config.provider,
    endpoint,
    model,
    ...(key ? { api_key: key } : {}),
    ...(clearAPIKey && !key ? { clear_api_key: true } : {}),
  };
}
