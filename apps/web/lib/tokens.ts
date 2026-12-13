/**
 * Design tokens that JavaScript needs (charts, the waterfall, the service
 * map). The source of truth for styling is app/tokens.css; tokens.test.ts
 * checks these values match it.
 */
export const tokens = {
  font: {
    sans: "Inter, system-ui, sans-serif",
    mono: "JetBrains Mono, ui-monospace, monospace",
  },
  size: { xs: 11, sm: 12, base: 13, md: 15, lg: 18, xl: 22 },
  space: [0, 2, 4, 8, 12, 16, 24, 32],
  radius: { sm: 3, md: 6 },
  motion: { fast: 100, base: 160, easing: "cubic-bezier(0.2, 0, 0, 1)" },
  severity: { trace: "zinc", debug: "slate", info: "sky", warn: "amber", error: "red", fatal: "fuchsia" },
} as const;

/** Okabe-Ito hues (colour-blind safe), per theme. Index = serviceColorIndex(). */
export const servicePalette = {
  dark: ["#e69f00", "#56b4e9", "#009e73", "#f0e442", "#0072b2", "#d55e00", "#cc79a7", "#999999"],
  light: ["#bf8400", "#4897c4", "#009e73", "#9a922a", "#0072b2", "#d55e00", "#c675a2", "#8e8e8e"],
} as const;

/**
 * Stable palette slot for a service: FNV-1a hash of the name, so a service
 * keeps its colour across the waterfall, map and charts, and across reloads.
 */
export function serviceColorIndex(service: string): number {
  let h = 0x811c9dc5;
  for (let i = 0; i < service.length; i++) {
    h ^= service.charCodeAt(i);
    h = Math.imul(h, 0x01000193);
  }
  return (h >>> 0) % servicePalette.dark.length;
}

/** CSS variable for a service's colour; follows the active theme. */
export function serviceColorVar(service: string): string {
  return `var(--service-${serviceColorIndex(service)})`;
}
