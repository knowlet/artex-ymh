# Web search provider expansion

Research date: 2026-11-30. Implementation base: `5ae1d15b4e45236af3f5441c9211bbc338570cde`.

## Decision and scope

Extend the existing search settings, per-agent opt-in and `web_search` tool with Anspire, Bocha Web Search, Bocha AI Search, Exa and Firecrawl. Keep DuckDuckGo, Brave, Tavily and DeepSeek compatible. Return ranked title/URL/description metadata; fetching complete pages remains a separate operation. Bocha's two APIs share one credential. Keep API keys write-only in settings responses and preserve omitted keys on partial updates. The existing dedicated search proxy remains separate from the task traffic proxy.

The pinned norma SDK does not export a provider registration hook. Build the additional Go adapters locally and integrate them through norma's existing CoreTool API. Use the same adapter for the settings probe and agent calls. No SDK fork, dependency upgrade, Python/Node service or database schema migration is needed. All providers remain opt-in. This implementation uses authenticated Firecrawl even though some current official pages also describe keyless access.

## Candidates and source evidence

| Source | Pinned version and inspected files | License evidence | Use and limitations |
| --- | --- | --- | --- |
| norma | [v0.4.4, `70d12d96de11030137b968e7637385fb09529109`](https://github.com/Autumn-27/norma/tree/70d12d96de11030137b968e7637385fb09529109); `tool/websearch.go`, `agentcore/agentcore.go` | [Apache-2.0](https://github.com/Autumn-27/norma/blob/70d12d96de11030137b968e7637385fb09529109/LICENSE) | Existing dependency, directly reused. Search is gated by configuration and tool permission, defaults to five results and caps at twenty. Provider construction is private; supports only the four existing backends. |
| Anspire-AI/Anspire-search | [`32f576fc5f9897baa0af9d6a40ee271dfdb9960e`, `scripts/search.py`](https://github.com/Anspire-AI/Anspire-search/blob/32f576fc5f9897baa0af9d6a40ee271dfdb9960e/scripts/search.py) | [MIT](https://github.com/Anspire-AI/Anspire-search/blob/32f576fc5f9897baa0af9d6a40ee271dfdb9960e/LICENSE) | Wire-contract reference only. GET with encoded parameters and Bearer auth; raw result mapping. Do not inherit its missing explicit timeout/response bounds. |
| BochaAI/bocha-search-mcp | [`285bf4064a3317ad0f29966da8af5e1fdace14f1`, `src/bocha_search_mcp/server.py`](https://github.com/BochaAI/bocha-search-mcp/blob/285bf4064a3317ad0f29966da8af5e1fdace14f1/src/bocha_search_mcp/server.py) | No LICENSE in inspected tree; not treated as reusable source | Behavior comparison only; no source copied. Distinguishes web/AI endpoints, non-streaming AI source-message parsing. Old hostname differs from current docs. |
| exa-labs/exa-js | [2.29.0, `caa21af54f74ad11f494cc0560b1d07e062bf51c`, `src/index.ts`](https://github.com/exa-labs/exa-js/blob/caa21af54f74ad11f494cc0560b1d07e062bf51c/src/index.ts) | [MIT](https://github.com/exa-labs/exa-js/blob/caa21af54f74ad11f494cc0560b1d07e062bf51c/LICENSE) | Wire-contract reference only. `search()` posts to `/search`, sends `x-api-key` and explicitly requests highlights. JS dependency unnecessary. |
| Firecrawl JS SDK | [`4e100307f247dcf6f92be0b408b4bff4f62422b0`, `apps/js-sdk/firecrawl/src/v2/methods/search.ts`](https://github.com/firecrawl/firecrawl/blob/4e100307f247dcf6f92be0b408b4bff4f62422b0/apps/js-sdk/firecrawl/src/v2/methods/search.ts), adjacent `types.ts` | [SDK MIT](https://github.com/firecrawl/firecrawl/blob/4e100307f247dcf6f92be0b408b4bff4f62422b0/apps/js-sdk/firecrawl/LICENSE); repository root is AGPL-3.0 | Wire-contract reference only. Checks both HTTP status and success envelope, reads `data.web`; omit scraping options for basic search. No SDK/server code copied. |

Research covered provider HTTP contracts and official adapters/SDKs, plus the existing Go tool integration. This is reference-based implementation, not a clean-room claim. No third-party implementation is vendored.

## Verified HTTP contracts

| Backend ID | Endpoint | Request | Response |
| --- | --- | --- | --- |
| `anspire` | GET `https://plugin.anspire.cn/api/ntsearch/search` | Bearer; URL-encoded `query`, `top_k`, `search_type=web` | `results[]`: title/url/content |
| `bocha` | POST `https://api.bocha.cn/v1/web-search` | Bearer; query/count, summary=true, freshness=noLimit | code=200; `data.webPages.value[]`: name/url/summary or snippet |
| `bocha-ai` | POST `https://api.bocha.cn/v1/ai-search` | Bearer; query/count, answer=false, stream=false, freshness=noLimit | code=200; `messages[]` with type=source/content_type=webpage; JSON-string content as page or value array |
| `exa` | POST `https://api.exa.ai/search` | x-api-key; query/numResults, type=auto, contents.highlights | `results[]`: title/url/highlights; text/summary fallback |
| `firecrawl` | POST `https://api.firecrawl.dev/v2/search` | Bearer; query/limit, sources=[{type:web}]; no scrapeOptions | success=true; `data.web[]`: title/url/description |

Official specifications: [Anspire](https://open.anspire.cn/document/docs/searchApi/), [Bocha Web](https://docs.bocha.cn/api/web-search), [Bocha AI](https://docs.bocha.cn/api/ai-search), [Exa](https://exa.ai/docs/reference/search), [Firecrawl](https://docs.firecrawl.dev/api-reference/endpoint/search).

Anspire documents 64 Unicode characters and top_k examples in tens through 50. Request a documented result bucket and trim locally to the tool limit. Do not silently truncate queries. Firecrawl documents a 500-character query maximum. Bocha errors can use a string code while success examples use a numeric code. AI Search returns source metadata separately from generated answers; ignore answers and non-web cards.

## Validation plan and remaining uncertainty

Use local synthetic HTTP fixtures to verify methods, URLs, headers, payloads, result normalization, empty results, envelope errors, malformed/oversized responses, query/count bounds, cancellation, proxy behavior and redirects. Verify stored-key isolation, partial settings updates, key clearing, restart persistence, per-agent/global enablement and settings probe dispatch. Run relevant Go tests/race checks and frontend type/build checks when their runtimes are available. No API keys or provider-account requests are required for fixtures.

No live provider compatibility, account quotas, billing, Bocha old-host compatibility or Anspire time-filter timezone has been verified. Source-code review is not a live-service test. Provider behavior may change; current endpoint documentation takes precedence over old adapters. The settings test deliberately makes one real request when an operator invokes it; the automated tests must use local fixtures.
