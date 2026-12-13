"use client";

import { useSyncExternalStore } from "react";

/** Below the md breakpoint (768px), where wide visualisations switch to a stacked layout. */
export const NARROW_QUERY = "(max-width: 767px)";

/** Tracks a CSS media query. Server render and hydration assume it does not match. */
export function useMediaQuery(query: string): boolean {
  return useSyncExternalStore(
    (cb) => {
      const m = window.matchMedia(query);
      m.addEventListener("change", cb);
      return () => m.removeEventListener("change", cb);
    },
    () => window.matchMedia(query).matches,
    () => false,
  );
}

export const useNarrow = () => useMediaQuery(NARROW_QUERY);
