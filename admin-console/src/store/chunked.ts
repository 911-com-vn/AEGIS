/**
 * F17-Δ11 #141: Keyed-subscription chunked store so updating one node/run
 * never re-renders unrelated UI consumers.
 */
export function createChunkedStore<T extends Record<string, unknown>>(initial: T) {
  const state: Record<string, unknown> = { ...initial };
  const listeners = new Map<keyof T, Set<() => void>>();

  return {
    get<K extends keyof T>(key: K): T[K] {
      return state[key as string] as T[K];
    },
    set<K extends keyof T>(key: K, value: T[K]): void {
      if (Object.is(state[key as string], value)) return;
      state[key as string] = value;
      listeners.get(key)?.forEach((fn) => fn());
    },
    subscribe<K extends keyof T>(key: K, fn: () => void): () => void {
      let set = listeners.get(key);
      if (!set) {
        set = new Set();
        listeners.set(key, set);
      }
      set.add(fn);
      return () => set?.delete(fn);
    },
  };
}
