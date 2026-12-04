import { getWebSearchProvider, WEB_SEARCH_PROVIDERS, webSearchKeyPatch, webSearchProbePatch } from "./web-search.ts";
import assert from "node:assert/strict";
import test from "node:test";

const credentials = {
  "brave-free": "brave_search_api_key",
  tavily: "tavily_search_api_key",
  anspire: "anspire_search_api_key",
  bocha: "bocha_search_api_key",
  "bocha-ai": "bocha_search_api_key",
  exa: "exa_search_api_key",
  firecrawl: "firecrawl_search_api_key",
};
const drafts = Object.fromEntries(Object.values(credentials).map((field) => [field, `fixture-${field}`]));

test("all supported search sources are selectable and unknown sources cannot select a credential", () => {
  assert.deepEqual(
    WEB_SEARCH_PROVIDERS.map(({ id }) => id).sort(),
    ["ddgs", "deepseek", ...Object.keys(credentials)].sort(),
  );
  for (const backend of ["", "EXA", "unknown", "__proto__"]) {
    assert.equal(getWebSearchProvider(backend), undefined);
    assert.deepEqual(webSearchKeyPatch(backend, "fixture-key"), {});
  }
});

for (const [backend, field] of Object.entries(credentials)) {
  test(`${backend} saves and clears only its credential, and never sends another draft to the probe`, () => {
    assert.deepEqual(webSearchKeyPatch(backend, " fixture-key "), { [field]: "fixture-key" });
    assert.deepEqual(webSearchKeyPatch(backend, ""), { [field]: "" });
    assert.deepEqual(webSearchProbePatch(backend, " socks5://proxy.example:1080 ", drafts), {
      web_search_backend: backend,
      web_search_proxy: "socks5://proxy.example:1080",
      [field]: drafts[field],
    });
    assert.deepEqual(webSearchProbePatch(backend, "", { ...drafts, [field]: "  " }), {
      web_search_backend: backend,
      web_search_proxy: "", // Explicit empty proxy means direct; omit blank keys to reuse saved ones.
    });
  });
}

test("Bocha's modes share credential state and draft while preserving the selected API", () => {
  assert.equal(getWebSearchProvider("bocha").keyStatusField, "bocha_key_set");
  assert.equal(getWebSearchProvider("bocha-ai").keyStatusField, "bocha_key_set");
  assert.deepEqual(webSearchKeyPatch("bocha", "fixture-key"), webSearchKeyPatch("bocha-ai", "fixture-key"));
  assert.equal(webSearchProbePatch("bocha-ai", "", drafts).web_search_backend, "bocha-ai");
});

test("keyless and LLM-based search never receive API-key drafts", () => {
  for (const backend of ["ddgs", "deepseek"]) {
    assert.deepEqual(webSearchProbePatch(backend, "", drafts), { web_search_backend: backend, web_search_proxy: "" });
    assert.deepEqual(webSearchKeyPatch(backend, "fixture-key"), {});
  }
});
