/** Replace a reducer slice without rerendering when its value did not change. */
export function setSlice<S, K extends keyof S>(state: S, key: K, next: S[K]): S {
  return next === state[key] ? state : { ...state, [key]: next };
}
