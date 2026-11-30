import assert from "node:assert/strict";
import { registerHooks } from "node:module";
import test from "node:test";

// Node's TypeScript loader strips types, while the app bundler also resolves
// extensionless local imports. Use the same source modules without a web server.
const libURL = new URL("./", import.meta.url).href;
const loader = registerHooks({
  resolve(specifier, context, nextResolve) {
    if (context.parentURL?.startsWith(libURL) && specifier.startsWith(".") && !/\.[cm]?[jt]sx?$/.test(specifier)) {
      return nextResolve(`${specifier}.ts`, context);
    }
    return nextResolve(specifier, context);
  },
});
const { mockHandle } = await import("./mock/handler.ts");
loader.deregister();

const request = (method, path, body) => mockHandle(method, path, body === undefined ? undefined : JSON.stringify(body));

test("settings demo preserves provider choice, exposes key status only, and supports explicit clearing", async () => {
  const written = await request("PUT", "/settings", {
    web_search_backend: "exa",
    exa_search_api_key: "fixture-secret",
  });
  assert.equal(written.web_search_backend, "exa");
  assert.equal(written.exa_key_set, true);
  assert.equal(written.exa_search_api_key, undefined);
  assert.ok(!JSON.stringify(written).includes("fixture-secret"));

  await request("PUT", "/settings", { workers: 4, exa_search_api_key: null });
  const preserved = await request("GET", "/settings");
  assert.equal(preserved.web_search_backend, "exa");
  assert.equal(preserved.exa_key_set, true);
  assert.equal(preserved.exa_search_api_key, undefined);
  assert.equal((await request("POST", "/settings/web-search/test", {})).ok, true);

  const cleared = await request("PUT", "/settings", { exa_search_api_key: "" });
  assert.equal(cleared.exa_key_set, false);
  assert.equal(cleared.exa_search_api_key, undefined);
  assert.equal((await request("POST", "/settings/web-search/test", {})).ok, false);
});

test("settings demo tests an unsaved key without persisting it", async () => {
  await request("PUT", "/settings", { web_search_backend: "exa", anspire_search_api_key: "" });
  const probed = await request("POST", "/settings/web-search/test", {
    web_search_backend: "anspire",
    anspire_search_api_key: "fixture-unsaved",
  });
  assert.equal(probed.ok, true);
  assert.equal(probed.backend, "anspire");
  const settings = await request("GET", "/settings");
  assert.equal(settings.anspire_key_set, false);
  assert.equal(settings.anspire_search_api_key, undefined);
  assert.equal(settings.web_search_backend, "exa");
  assert.equal((await request("POST", "/settings/web-search/test", { web_search_backend: "unsupported" })).ok, false);
});

test("settings demo shares Bocha credentials across both APIs and ignores unrelated probe keys", async () => {
  await request("PUT", "/settings", { web_search_backend: "bocha", bocha_search_api_key: "fixture-bocha" });
  assert.equal((await request("POST", "/settings/web-search/test", { web_search_backend: "bocha-ai" })).ok, true);
  await request("PUT", "/settings", { bocha_search_api_key: "" });
  assert.equal(
    (
      await request("POST", "/settings/web-search/test", {
        web_search_backend: "bocha-ai",
        exa_search_api_key: "fixture-unrelated",
      })
    ).ok,
    false,
  );
});
