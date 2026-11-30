import assert from "node:assert/strict";
import { registerHooks } from "node:module";
import { extname } from "node:path";
import test from "node:test";

// Next/TypeScript resolve extensionless imports; Node's test runner needs the
// equivalent .ts resolution when it loads this reducer directly.
registerHooks({
  resolve(specifier, context, nextResolve) {
    if (specifier.startsWith(".") && !extname(specifier)) return nextResolve(`${specifier}.ts`, context);
    return nextResolve(specifier, context);
  },
});

const { commandsPageReducer, initialCommandsPageState } = await import("./commands-page.reducer.ts");

function reduce(state, ...actions) {
  return actions.reduce(commandsPageReducer, state);
}

test("debounced filters reset pagination together and keep raw search independent", () => {
  const onLaterPage = reduce(initialCommandsPageState, { type: "pagination/pageChanged", page: 3 });
  const typing = reduce(onLaterPage, { type: "queryChanged", query: "  shell  " });
  assert.equal(typing.pagination.page, 3);
  assert.equal(typing.filters.debouncedQuery, "");

  const filtered = reduce(typing, { type: "queryDebounced" });
  assert.equal(filtered.filters.debouncedQuery, "shell");
  assert.equal(filtered.pagination.page, 0);
  assert.equal(reduce(filtered, { type: "queryDebounced" }), filtered);

  const taskFiltered = reduce(
    filtered,
    { type: "pagination/pageChanged", page: 2 },
    {
      type: "taskFilterChanged",
      task: "1a2-3",
    },
  );
  assert.equal(taskFiltered.filters.task, "123");
  assert.equal(taskFiltered.pagination.page, 0);
});

test("page size resets once and invalid page actions preserve state", () => {
  const onLaterPage = reduce(initialCommandsPageState, { type: "pagination/pageChanged", page: 4 });
  const resized = reduce(onLaterPage, { type: "pagination/sizeChanged", size: 25 });
  assert.deepEqual(resized.pagination, { page: 0, size: 25, firstPage: 0 });
  assert.equal(reduce(resized, { type: "pagination/sizeChanged", size: 25 }), resized);
  assert.equal(reduce(resized, { type: "pagination/sizeChanged", size: 0 }), resized);
  assert.equal(reduce(resized, { type: "pagination/pageChanged", page: Number.NaN }), resized);
  assert.equal(reduce(resized, { type: "pagination/pageChanged", page: -10 }), resized);
});

test("list loading, selection and stats changes remain independent", () => {
  const command = { id: 7, tool: "Bash" };
  const stat = { tool: "Bash", total: 1, errors: 0 };
  const loading = reduce(initialCommandsPageState, { type: "list/loadStarted" });
  assert.equal(loading.list.loading, true);
  assert.equal(reduce(loading, { type: "list/loadStarted" }), loading);

  const loaded = reduce(
    loading,
    { type: "list/loaded", items: [command], total: 8 },
    {
      type: "list/loadFinished",
    },
  );
  assert.deepEqual(loaded.list, { items: [command], total: 8, loading: false });
  const selected = reduce(loaded, { type: "selected", command });
  assert.equal(selected.selected, command);
  assert.equal(selected.list, loaded.list);

  const withStats = reduce(
    selected,
    { type: "statsOpenChanged", open: true },
    { type: "statsLoadStarted" },
    {
      type: "statsLoaded",
      items: [stat],
    },
    { type: "statsLoadFinished" },
  );
  assert.deepEqual(withStats.stats, { open: true, items: [stat], loading: false });
  assert.equal(withStats.list, loaded.list);
  assert.equal(reduce(withStats, { type: "statsOpenChanged", open: true }), withStats);
  assert.equal(reduce(withStats, { type: "selected", command: null }).selected, null);
});
