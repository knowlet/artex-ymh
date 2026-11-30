import type { Settings, WebSearchProbeRequest } from "./types";

export type WebSearchKeyField =
  | "brave_search_api_key"
  | "tavily_search_api_key"
  | "anspire_search_api_key"
  | "bocha_search_api_key"
  | "exa_search_api_key"
  | "firecrawl_search_api_key";

type WebSearchKeyStatusField =
  | "brave_key_set"
  | "tavily_key_set"
  | "anspire_key_set"
  | "bocha_key_set"
  | "exa_key_set"
  | "firecrawl_key_set";

interface WebSearchProvider {
  id: string;
  label: string;
  name: string;
  keyField?: WebSearchKeyField;
  keyStatusField?: WebSearchKeyStatusField;
  keyLabel?: string;
  docsURL?: string;
  note?: string;
}

// Bocha's Web and AI APIs deliberately share one saved key and one input draft.
export const WEB_SEARCH_PROVIDERS: readonly WebSearchProvider[] = [
  { id: "ddgs", label: "DuckDuckGo（ddgs · 无需 Key）", name: "DuckDuckGo" },
  {
    id: "brave-free",
    label: "Brave（需 Key）",
    name: "Brave",
    keyField: "brave_search_api_key",
    keyStatusField: "brave_key_set",
    keyLabel: "Brave Search API Key",
    docsURL: "https://brave.com/search/api/",
  },
  {
    id: "tavily",
    label: "Tavily（需 Key）",
    name: "Tavily",
    keyField: "tavily_search_api_key",
    keyStatusField: "tavily_key_set",
    keyLabel: "Tavily Search API Key",
    docsURL: "https://docs.tavily.com/documentation/api-reference/endpoint/search",
  },
  {
    id: "anspire",
    label: "Anspire AI Search（需 Key）",
    name: "Anspire AI Search",
    keyField: "anspire_search_api_key",
    keyStatusField: "anspire_key_set",
    keyLabel: "Anspire API Key",
    docsURL: "https://open.anspire.cn/document/docs/searchApi/",
    note: "查询最多 64 个字符；超出时返回错误，不会自动截断。",
  },
  {
    id: "bocha",
    label: "Bocha Web Search（需 Key）",
    name: "Bocha Web Search",
    keyField: "bocha_search_api_key",
    keyStatusField: "bocha_key_set",
    keyLabel: "Bocha API Key",
    docsURL: "https://docs.bocha.cn/api/web-search",
    note: "与 Bocha AI Search 共用 API Key，返回网页标题、链接和摘要。",
  },
  {
    id: "bocha-ai",
    label: "Bocha AI Search（需 Key）",
    name: "Bocha AI Search",
    keyField: "bocha_search_api_key",
    keyStatusField: "bocha_key_set",
    keyLabel: "Bocha API Key",
    docsURL: "https://docs.bocha.cn/api/ai-search",
    note: "与 Bocha Web Search 共用 API Key，仅返回网页来源，不生成回答。",
  },
  {
    id: "exa",
    label: "Exa（需 Key）",
    name: "Exa",
    keyField: "exa_search_api_key",
    keyStatusField: "exa_key_set",
    keyLabel: "Exa API Key",
    docsURL: "https://exa.ai/docs/reference/search",
  },
  {
    id: "firecrawl",
    label: "Firecrawl（需 Key）",
    name: "Firecrawl",
    keyField: "firecrawl_search_api_key",
    keyStatusField: "firecrawl_key_set",
    keyLabel: "Firecrawl API Key",
    docsURL: "https://docs.firecrawl.dev/api-reference/endpoint/search",
    note: "使用 API Key 验证的 v2 网页搜索；不启用正文抓取。查询最多 500 个字符。",
  },
  { id: "deepseek", label: "DeepSeek（官方）", name: "DeepSeek" },
];

export function getWebSearchProvider(backend: string): WebSearchProvider | undefined {
  return WEB_SEARCH_PROVIDERS.find((provider) => provider.id === backend);
}

export function webSearchKeyPatch(backend: string, value: string): Partial<Settings> {
  const field = getWebSearchProvider(backend)?.keyField;
  return field ? { [field]: value.trim() } : {};
}

export function webSearchProbePatch(
  backend: string,
  proxy: string,
  drafts: Partial<Record<WebSearchKeyField, string>>,
): WebSearchProbeRequest {
  const patch: WebSearchProbeRequest = { web_search_backend: backend, web_search_proxy: proxy.trim() };
  const field = getWebSearchProvider(backend)?.keyField;
  const value = field ? drafts[field]?.trim() : "";
  // An omitted key uses the saved credential; never send another provider's draft.
  if (field && value) patch[field] = value;
  return patch;
}
