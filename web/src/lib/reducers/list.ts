/** Server-loaded rows and the loading state shared by list pages. */
export type ListState<T> = {
  items: T[];
  total: number;
  loading: boolean;
};

export type ListAction<T> =
  | { type: "list/loadStarted" }
  | { type: "list/loaded"; items: T[]; total: number }
  | { type: "list/loadFinished" };

export function createList<T>(): ListState<T> {
  return { items: [], total: 0, loading: false };
}

export function isListAction<T>(action: { type: string }): action is ListAction<T> {
  return action.type === "list/loadStarted" || action.type === "list/loaded" || action.type === "list/loadFinished";
}

export function listReducer<T>(state: ListState<T>, action: ListAction<T>): ListState<T> {
  switch (action.type) {
    case "list/loadStarted":
      return state.loading ? state : { ...state, loading: true };
    case "list/loaded":
      return { ...state, items: action.items, total: action.total };
    case "list/loadFinished":
      return state.loading ? { ...state, loading: false } : state;
  }
}
