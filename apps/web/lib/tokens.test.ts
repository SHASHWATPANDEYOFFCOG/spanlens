import { readFileSync } from "node:fs";
import { join } from "node:path";
import { describe, expect, it } from "vitest";
import { serviceColorIndex, servicePalette, tokens } from "./tokens";

const css = readFileSync(join(__dirname, "..", "app", "tokens.css"), "utf8");

function block(selector: string): string {
  // The first rule body that starts with the selector and defines colours.
  const re = new RegExp(`${selector.replace(".", "\\.")}\\s*\\{([^}]*--background[^}]*)\\}`);
  const m = css.match(re);
  if (!m) throw new Error(`no colour block for ${selector}`);
  return m[1];
}

describe("tokens.ts mirrors tokens.css", () => {
  it.each([
    ["dark", ".dark"],
    ["light", ":root"],
  ] as const)("%s service palette", (theme, selector) => {
    const body = block(selector);
    servicePalette[theme].forEach((hex, i) => {
      expect(body).toContain(`--service-${i}: ${hex};`);
    });
  });

  it("type scale", () => {
    for (const [name, px] of Object.entries(tokens.size)) {
      expect(css).toContain(`--text-${name}: ${px}px;`);
    }
  });

  it("motion", () => {
    expect(css).toContain(`--duration-fast: ${tokens.motion.fast}ms;`);
    expect(css).toContain(`--duration-base: ${tokens.motion.base}ms;`);
    expect(css).toContain(`--ease-standard: ${tokens.motion.easing};`);
  });

  it("radii", () => {
    expect(css).toContain(`--radius-sm: ${tokens.radius.sm}px;`);
    expect(css).toContain(`--radius-md: ${tokens.radius.md}px;`);
  });
});

describe("serviceColorIndex", () => {
  it("is stable and in range", () => {
    for (const name of ["checkout", "inventory", "frontend-api", "", "a-very-long-service-name-with-unicode-é"]) {
      const i = serviceColorIndex(name);
      expect(i).toBe(serviceColorIndex(name));
      expect(i).toBeGreaterThanOrEqual(0);
      expect(i).toBeLessThan(8);
    }
  });

  it("spreads services across the palette", () => {
    const used = new Set(Array.from({ length: 200 }, (_, n) => serviceColorIndex(`service-${n}`)));
    expect(used.size).toBe(8);
  });
});
