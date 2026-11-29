import { createContext, useContext } from 'react';

export interface PageCacheEntry<T = unknown> {
  data?: T;
  scrollX: number;
  scrollY: number;
  updatedAt: number;
}

const MAX_CACHE_ENTRIES = 50;

class PageCacheStore {
  private entries = new Map<string, PageCacheEntry>();
  private scrollContainer: HTMLElement | null = null;

  setScrollContainer(el: HTMLElement | null): void {
    this.scrollContainer = el;
  }

  getScrollPosition(): { x: number; y: number } {
    if (this.scrollContainer) {
      return { x: this.scrollContainer.scrollLeft, y: this.scrollContainer.scrollTop };
    }
    return { x: window.scrollX, y: window.scrollY };
  }

  getCurrentUrl(): string {
    return window.location.pathname + window.location.search;
  }

  getEntry<T = unknown>(url: string): PageCacheEntry<T> | undefined {
    const entry = this.entries.get(url);
    if (!entry) return undefined;
    // Refresh LRU order
    this.entries.delete(url);
    this.entries.set(url, entry);
    return entry as PageCacheEntry<T>;
  }

  getData<T = unknown>(url: string): T | undefined {
    return this.getEntry<T>(url)?.data;
  }

  hasData(url: string): boolean {
    const entry = this.entries.get(url);
    return entry !== undefined && entry.data !== undefined;
  }

  setData<T = unknown>(url: string, data: T): void {
    const existing = this.entries.get(url);
    const pos = this.getScrollPosition();
    const entry: PageCacheEntry<T> = {
      data,
      scrollX: existing?.scrollX ?? pos.x,
      scrollY: existing?.scrollY ?? pos.y,
      updatedAt: Date.now(),
    };
    this.entries.delete(url);
    this.entries.set(url, entry);
    this.evictIfNeeded();
  }

  saveScroll(url: string, scrollX: number, scrollY: number): void {
    const existing = this.entries.get(url);
    const entry: PageCacheEntry = {
      data: existing?.data,
      scrollX,
      scrollY,
      updatedAt: Date.now(),
    };
    this.entries.delete(url);
    this.entries.set(url, entry);
    this.evictIfNeeded();
  }

  restoreScroll(url: string, onDone?: () => void): void {
    const entry = this.entries.get(url);
    const targetX = entry?.scrollX ?? 0;
    const targetY = entry?.scrollY ?? 0;
    window.requestAnimationFrame(() => {
      if (this.scrollContainer) {
        this.scrollContainer.scrollTo(targetX, targetY);
      } else {
        window.scrollTo(targetX, targetY);
      }
      window.requestAnimationFrame(() => {
        onDone?.();
      });
    });
  }

  clear(): void {
    this.entries.clear();
  }

  private evictIfNeeded(): void {
    while (this.entries.size > MAX_CACHE_ENTRIES) {
      const oldestKey = this.entries.keys().next().value;
      if (oldestKey === undefined) break;
      this.entries.delete(oldestKey);
    }
  }
}

export const pageCache = new PageCacheStore();

export interface NavigationCacheContextValue {
  isPopState: boolean;
  navSeq: number;
  finishScrollRestore: () => void;
}

export const NavigationCacheContext = createContext<NavigationCacheContextValue>({
  isPopState: false,
  navSeq: 0,
  finishScrollRestore: () => {},
});

export function useNavigationCache(): NavigationCacheContextValue {
  return useContext(NavigationCacheContext);
}
