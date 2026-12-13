# UI consistency audit

## Baseline, 2026-12-14

There are three signed-in or auth screens: login, signup and API keys. Findings from reading the source:

| # | Finding | Where | Fix |
| --- | --- | --- | --- |
| 1 | No navigation: the shell has a header but no sidebar, so there is no way to reach other views | `components/app-shell.tsx` | Sidebar with the spec's routes; top bar with time range |
| 2 | Page padding is set in the shell (`px-6 py-6`) and no page container width exists | shell | `PageContainer` with one max width and one padding |
| 3 | `EmptyState` is left-aligned and has no setup hint slot | `components/states.tsx` | Centred, with an optional hint and action |
| 4 | `LoadingState` is a single line, so layout jumps when content arrives | `components/states.tsx` | Optional `minHeight` so it reserves the content's space |
| 5 | Button default height is 36 px, but data-dense rows want 28-32 px. Two heights are in use (h-9, h-8) | `ui/button.tsx` | Keep the shadcn sizes; page actions use `sm` (32 px) and toolbars use `sm` |
| 6 | Input is 36 px tall, mismatching `sm` buttons in filter bars | `ui/input.tsx` | Filter bars pass `h-8` through a shared `FilterBar` |
| 7 | Layout dimensions (sidebar width, header height) are not tokens | `tokens.css` | Add `--sidebar-width`, `--header-height` |

### Resolution

| # | Status | How |
| --- | --- | --- |
| 1 | Fixed | `AppShell` has a sidebar (Investigate, Setup), a mobile navigation dialog, a skip link and a top bar with the time range picker |
| 2 | Fixed | `PageContainer` (`max-w-page`, 1600 px) owns page width and padding; the shell no longer pads |
| 3 | Fixed | `EmptyState` is centred and takes an icon, a hint and an action |
| 4 | Fixed | `LoadingState` and `EmptyState` take `minHeight` |
| 5, 6 | Fixed | Controls share one height token, `--spacing-control` (32 px, `h-control`), used by `TextInput`, `Select`, `Segmented` and `sm` buttons |
| 7 | Fixed | `--spacing-sidebar` (208 px), `--spacing-header` (48 px), `--spacing-row` (28 px), `--spacing-control` and `--container-page` in `app/tokens.css` |

### Accepted warnings

ESLint reports two warnings, both `react-hooks/incompatible-library`, at `features/traces/waterfall.tsx` and `features/logs/logs-view.tsx`. React Compiler skips memoizing components that call TanStack Virtual's `useVirtualizer`, because the hook returns functions that change every render. The components still work. Measured on the 5,000-span trace, they stay inside the frame budget (see `docs/benchmarks/frontend.md`). The warnings stay visible on purpose and are not disabled.

## Visual QA log

Each entry records:

- the page;
- the viewport;
- the screenshot file under `apps/web/e2e/screenshots/`;
- what was inspected;
- what changed.

An entry is added only after the screenshot has been opened and looked at.

| Date | Page | Viewports | Result |
| --- | --- | --- | --- |
| 2026-12-14 | Services | 1440 dark; 390 dark | Sidebar, metrics strip, sortable table with sparklines. 390: metrics wrap to 2×2, table hides secondary columns. No change |
| 2026-12-14 | Trace detail | 1440 dark and light; 390 dark | Header, skew warning, critical-path sentence, waterfall ticks and bars align with the time axis. 390 uses the stacked waterfall. No change |
| 2026-12-14 | Trace detail, span drawer | 1440 dark | Drawer header, tabs, span logs. Logs show the severity misalignment fixed below |
| 2026-12-14 | Traces search | 1440 dark; 390 dark | 1440 correct. **390: the Duration and Status columns were clipped at the right edge.** Fixed: on mobile Start and Status are hidden; the root cell shows the start time and an error badge. Re-inspected: fits |
| 2026-12-14 | Service detail | 1440 dark and light | **"Failing traces" and "Slow traces" listed all 60 traces.** Cause: the test fixture ignored `status`, `min_duration_ms` and `limit` (the page sends them). Fixed the fixture to filter and page like `GET /traces`. **Error badges were not aligned, because durations have different text widths.** Fixed: durations have a fixed width and are right-aligned. Re-inspected: aligned |
| 2026-12-14 | Logs | 1440 dark; 390 dark | **Severity labels sat about 3 px below the time and body baseline.** Cause: mixed line heights. Fixed: every cell uses a 20 px line box. **390: the body column was squeezed to a sliver and clamped.** Fixed: the body wraps under the metadata row below `md`. Re-inspected both |
| 2026-12-14 | Service map | 1440 dark; 390 dark | **Arrowheads scaled with stroke width and were oversized; all grey.** Fixed: `markerUnits="userSpaceOnUse"`, fill `context-stroke`. **390: the graph was cut off and `inventory` was off-screen.** Fixed: the ELK layout runs top to bottom below `md`. Re-inspected both |
| 2026-12-14 | Onboarding | 390 dark | **The copy button overlapped code text in horizontally scrolling snippets.** Fixed: the button sits on a full-height surface backdrop with a fade. Re-inspected |
| 2026-12-14 | API keys | 390 dark | **The Revoke action was clipped and names wrapped mid-word.** Fixed: Kind is hidden below `sm` (the key prefix already says it) and names do not wrap. Re-inspected |

Full-page captures show the sidebar ending at the first viewport height. It is `sticky top-0 h-dvh`, so in a browser it stays pinned while the page scrolls. This is a capture artefact, not a layout defect.

Not yet inspected by eye: the 768, 1024, 1280 and 1920 captures of each page. The suite checks them automatically for horizontal overflow and they pass, but nobody has looked at them.
