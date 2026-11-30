/** Pagination state shared by server-loaded list pages. */
export type Pagination = {
  page: number;
  size: number;
  firstPage: 0 | 1;
};

export type PaginationAction =
  | { type: "pagination/pageChanged"; page: number }
  | { type: "pagination/sizeChanged"; size: number };

export function createPagination(size: number, firstPage: 0 | 1 = 0): Pagination {
  return { page: firstPage, size, firstPage };
}

export function isPaginationAction(action: { type: string }): action is PaginationAction {
  return action.type === "pagination/pageChanged" || action.type === "pagination/sizeChanged";
}

export function toFirstPage(pagination: Pagination): Pagination {
  return pagination.page === pagination.firstPage ? pagination : { ...pagination, page: pagination.firstPage };
}

export function paginationReducer(state: Pagination, action: PaginationAction): Pagination {
  switch (action.type) {
    case "pagination/pageChanged": {
      if (!Number.isInteger(action.page)) return state;
      const page = Math.max(state.firstPage, action.page);
      return page === state.page ? state : { ...state, page };
    }
    case "pagination/sizeChanged":
      if (!Number.isInteger(action.size) || action.size <= 0 || action.size === state.size) return state;
      return { ...state, page: state.firstPage, size: action.size };
  }
}
