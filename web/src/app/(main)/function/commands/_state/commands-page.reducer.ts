import type { CommandRecord, ToolStat } from "@/lib/types";

import {
  createList,
  isListAction,
  type ListAction,
  type ListState,
  listReducer,
} from "../../../../../lib/reducers/list";
import {
  createPagination,
  isPaginationAction,
  type Pagination,
  type PaginationAction,
  paginationReducer,
  toFirstPage,
} from "../../../../../lib/reducers/pagination";
import { setSlice } from "../../../../../lib/reducers/slice";

export const DEFAULT_PAGE_SIZE = 50;

export type CommandsPageState = {
  filters: {
    query: string;
    debouncedQuery: string;
    task: string;
  };
  pagination: Pagination;
  list: ListState<CommandRecord>;
  stats: {
    open: boolean;
    items: ToolStat[];
    loading: boolean;
  };
  selected: CommandRecord | null;
};

export type CommandsPageAction =
  | PaginationAction
  | ListAction<CommandRecord>
  | { type: "queryChanged"; query: string }
  | { type: "queryDebounced" }
  | { type: "taskFilterChanged"; task: string }
  | { type: "statsOpenChanged"; open: boolean }
  | { type: "statsLoadStarted" }
  | { type: "statsLoaded"; items: ToolStat[] }
  | { type: "statsLoadFinished" }
  | { type: "selected"; command: CommandRecord | null };

export const initialCommandsPageState: CommandsPageState = {
  filters: { query: "", debouncedQuery: "", task: "" },
  pagination: createPagination(DEFAULT_PAGE_SIZE),
  list: createList<CommandRecord>(),
  stats: { open: false, items: [], loading: false },
  selected: null,
};

export function commandsPageReducer(state: CommandsPageState, action: CommandsPageAction): CommandsPageState {
  if (isPaginationAction(action)) return setSlice(state, "pagination", paginationReducer(state.pagination, action));
  if (isListAction<CommandRecord>(action)) return setSlice(state, "list", listReducer(state.list, action));

  switch (action.type) {
    case "queryChanged":
      if (action.query === state.filters.query) return state;
      return { ...state, filters: { ...state.filters, query: action.query } };
    case "queryDebounced": {
      const debouncedQuery = state.filters.query.trim();
      if (debouncedQuery === state.filters.debouncedQuery) return state;
      return { ...state, filters: { ...state.filters, debouncedQuery }, pagination: toFirstPage(state.pagination) };
    }
    case "taskFilterChanged": {
      const task = action.task.replace(/\D/g, "");
      if (task === state.filters.task) return state;
      return { ...state, filters: { ...state.filters, task }, pagination: toFirstPage(state.pagination) };
    }
    case "statsOpenChanged":
      if (action.open === state.stats.open) return state;
      return { ...state, stats: { ...state.stats, open: action.open } };
    case "statsLoadStarted":
      return state.stats.loading ? state : { ...state, stats: { ...state.stats, loading: true } };
    case "statsLoaded":
      return { ...state, stats: { ...state.stats, items: action.items } };
    case "statsLoadFinished":
      return state.stats.loading ? { ...state, stats: { ...state.stats, loading: false } } : state;
    case "selected":
      return action.command === state.selected ? state : { ...state, selected: action.command };
    default:
      return state;
  }
}
