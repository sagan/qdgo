/// <reference lib="webworker" />
import { clientsClaim } from "workbox-core";
import { cleanupOutdatedCaches, createHandlerBoundToURL, precacheAndRoute } from "workbox-precaching";
import { NavigationRoute, registerRoute } from "workbox-routing";

declare let self: ServiceWorkerGlobalScope;

const API_CACHE_NAME = "qdgo-api-cache-v1";

const NON_CACHEABLE_PREFIXES = [
  "/api/v1/auth/",
  "/api/v1/health",
  "/api/v1/tasks/run-batch",
  "/api/v1/settings/bun/detect",
  "/api/v1/settings/database",
  "/api/v1/templates/qd-repo",
];

function isCacheableApiGet(request: Request, url: URL): boolean {
  if (request.method !== "GET") return false;
  if (url.origin !== self.location.origin) return false;
  if (!url.pathname.startsWith("/api/v1/")) return false;
  if (url.pathname.endsWith("/screenshot")) return false;
  return !NON_CACHEABLE_PREFIXES.some((prefix) => url.pathname.startsWith(prefix));
}

self.skipWaiting();
clientsClaim();

cleanupOutdatedCaches();
precacheAndRoute(self.__WB_MANIFEST);

registerRoute(
  new NavigationRoute(createHandlerBoundToURL("/index.html"), {
    denylist: [/^\/api/, /^\/mcp/],
  }),
);

self.addEventListener("fetch", (event: FetchEvent) => {
  const { request } = event;
  const url = new URL(request.url);
  if (!isCacheableApiGet(request, url)) {
    return;
  }

  event.respondWith(
    (async () => {
      const response = await fetch(request);
      if (response.ok) {
        const cache = await caches.open(API_CACHE_NAME);
        await cache.put(url.toString(), response.clone());
      } else if (response.status === 401) {
        await caches.delete(API_CACHE_NAME);
      }
      return response;
    })(),
  );
});

self.addEventListener("message", (event: ExtendableMessageEvent) => {
  if (event.data?.type === "CLEAR_API_CACHE") {
    event.waitUntil(caches.delete(API_CACHE_NAME));
  }
});
