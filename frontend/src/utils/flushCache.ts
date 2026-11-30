/**
 * Unregister all active service workers, delete all Cache Storage entries,
 * and reload the page so fresh assets are fetched from the network.
 */
export async function flushCacheAndServiceWorker(): Promise<void> {
  if ("serviceWorker" in navigator) {
    const registrations = await navigator.serviceWorker.getRegistrations();
    await Promise.all(registrations.map((registration) => registration.unregister()));
  }

  if ("caches" in window) {
    const cacheNames = await window.caches.keys();
    await Promise.all(cacheNames.map((name) => window.caches.delete(name)));
  }

  window.location.reload();
}
