# Frontend benchmarks

Only numbers produced by a command in this repository are listed here, with the command and the conditions. Nothing is extrapolated.

## Waterfall with 5,000 spans

**Command:** `npx playwright test -g "5,000-span"` in `apps/web` (test: `e2e/ui.spec.ts`).

**What it does:**

1. Loads a trace of 5,000 spans from the test fixture. The API is mocked, so this measures rendering, not the network or ClickHouse.
2. Checks that fewer than 80 tree rows are in the DOM. The list is virtualized.
3. Scrolls the tree 60 times, 400 px at a time.
4. Records the time between successive animation frames.

**Conditions:** headless Chromium from Playwright 1.66, production build (`next build` then `next start`), viewport 1440x900, on a Windows laptop with 6 GB RAM. Another Playwright worker was running at the same time.

| Run | Date | p50 | p95 | max | Rows in DOM |
| --- | --- | --- | --- | --- | --- |
| 1 | 2026-12-14 | 18 ms | 27 ms | 45 ms | < 80 |
| 2 | 2026-12-14 | 18 ms | 29 ms | 35 ms | < 80 |

**Reading:**

- A 60 Hz display has 16.7 ms per frame. The median is just above that, so scrolling holds roughly 55 frames per second in this setup, not a steady 60.
- Headless Chromium paces frames differently from a visible browser, so these numbers are indicative only.
- This was not measured on a desktop browser with a display, or on a phone.

**Not measured yet:**

- Initial render time of the 5,000-span trace.
- Memory use.
- Log list scroll with 10,000 lines.
