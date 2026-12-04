export const API_CACHE_NAME = "qdgo-api-cache-v1";

let activeBackgroundRefreshes = 0;
const refreshListeners = new Set<() => void>();

function notifyRefreshListeners(): void {
  refreshListeners.forEach((listener) => listener());
}

export function beginBackgroundRefresh(): void {
  activeBackgroundRefreshes += 1;
  notifyRefreshListeners();
}

export function endBackgroundRefresh(): void {
  activeBackgroundRefreshes = Math.max(0, activeBackgroundRefreshes - 1);
  notifyRefreshListeners();
}

export function getBackgroundRefreshCount(): number {
  return activeBackgroundRefreshes;
}

export function subscribeBackgroundRefresh(listener: () => void): () => void {
  refreshListeners.add(listener);
  return () => {
    refreshListeners.delete(listener);
  };
}

function toAbsoluteUrl(path: string): string {
  return new URL(path, window.location.origin).toString();
}

export async function readApiCache<T>(path: string): Promise<T | undefined> {
  if (typeof window === "undefined" || !("caches" in window)) return undefined;
  try {
    const cache = await window.caches.open(API_CACHE_NAME);
    const res = await cache.match(toAbsoluteUrl(path));
    if (!res || !res.ok) return undefined;
    return (await res.json()) as T;
  } catch {
    return undefined;
  }
}

export async function writeApiCache(path: string, response: Response): Promise<void> {
  if (typeof window === "undefined" || !("caches" in window) || !response.ok) return;
  try {
    const cache = await window.caches.open(API_CACHE_NAME);
    await cache.put(toAbsoluteUrl(path), response.clone());
  } catch {
    // Ignore Cache Storage errors (e.g., private browsing or quota exceeded)
  }
}

export async function clearApiCache(): Promise<void> {
  if (typeof window !== "undefined" && "caches" in window) {
    try {
      await window.caches.delete(API_CACHE_NAME);
    } catch {
      // Ignore Cache Storage errors
    }
  }
  if (typeof navigator !== "undefined" && navigator.serviceWorker?.controller) {
    navigator.serviceWorker.controller.postMessage({ type: "CLEAR_API_CACHE" });
  }
}

export async function invalidateApiCache(prefixes: string[]): Promise<void> {
  if (typeof window === "undefined" || !("caches" in window) || prefixes.length === 0) return;
  try {
    const cache = await window.caches.open(API_CACHE_NAME);
    const requests = await cache.keys();
    await Promise.all(
      requests.map((req) => {
        const url = new URL(req.url);
        if (prefixes.some((prefix) => url.pathname.startsWith(prefix))) {
          return cache.delete(req);
        }
        return Promise.resolve(false);
      }),
    );
  } catch {
    // Ignore Cache Storage errors
  }
}

export function prefetchApiPaths(paths: string[]): void {
  if (typeof window === "undefined" || paths.length === 0) return;
  for (const path of paths) {
    fetch(path, {
      credentials: "include",
      headers: { "Content-Type": "application/json" },
    })
      .then((res) => {
        if (res.ok && !navigator.serviceWorker?.controller) {
          return writeApiCache(path, res);
        }
        return undefined;
      })
      .catch(() => {
        // Best-effort background re-cache
      });
  }
}

export async function invalidateAndPrefetch(prefixes: string[], prefetchPaths: string[]): Promise<void> {
  await invalidateApiCache(prefixes);
  prefetchApiPaths(prefetchPaths);
}

export function isAbortError(err: unknown): boolean {
  return err instanceof DOMException && err.name === "AbortError";
}

export async function loadWithSwr<T>(options: {
  readCache: () => Promise<T | undefined>;
  fetchFresh: (signal?: AbortSignal) => Promise<T>;
  applyData: (data: T, isCached: boolean) => void;
  onError?: (err: unknown) => void;
  signal?: AbortSignal;
  skipCache?: boolean;
}): Promise<void> {
  const { readCache, fetchFresh, applyData, onError, signal, skipCache } = options;

  if (!skipCache) {
    const cached = await readCache();
    if (signal?.aborted) return;
    if (cached !== undefined) {
      applyData(cached, true);
    }
  }

  beginBackgroundRefresh();
  try {
    const fresh = await fetchFresh(signal);
    if (signal?.aborted) return;
    applyData(fresh, false);
  } catch (err: unknown) {
    if (isAbortError(err) || signal?.aborted) return;
    onError?.(err);
  } finally {
    endBackgroundRefresh();
  }
}
