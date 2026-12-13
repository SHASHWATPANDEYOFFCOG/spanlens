# Component inventory

This lists every reusable UI component, where it lives and what checks it. Each component appears once. Pages compose these components and do not restyle them.

**Tests column:**

- "Playwright" means `apps/web/e2e/ui.spec.ts` renders the component against the mocked API. It runs axe and checks for horizontal overflow at 390-1920 px.
- "Vitest" means a unit test covers the logic behind it.

| Component | Path | Used by | States covered | Keyboard | Tests | Status |
| --- | --- | --- | --- | --- | --- | --- |
| Button, Input, Label | `components/ui/*` | all | disabled, invalid, focus | native | Playwright | Complete (shadcn) |
| ThemeToggle | `components/theme-toggle.tsx` | shell, auth | light, dark, persisted | native button | Playwright (theme test) | Complete |
| AppShell | `components/app-shell.tsx` | signed-in pages | session loading, mobile nav | skip link, dialog focus trap | Playwright (mobile nav test) | Complete |
| PageContainer, PageHeader, Section, Metric, Toolbar | `components/layout.tsx` | every page | — | — | Playwright | Complete |
| LoadingState, EmptyState, ErrorState | `components/states.tsx` | every data view | loading with reserved height, empty with next step, error with request ID and retry | retry button | Playwright (empty, error tests) | Complete |
| ServiceBadge, ErrorBadge, SeverityBadge, DurationText | `components/badges.tsx` | tables, waterfall, logs | — | — | Playwright | Complete |
| Field, TextInput, Select, Segmented | `components/form.tsx` | filter bars, key form | focus, disabled | native and radio group | Playwright | Complete |
| Drawer | `components/drawer.tsx` | span drawer | open, close, focus return to opener | Esc, focus trap | Playwright (waterfall test) | Complete |
| AttributeTable, CopyIcon | `components/attribute-table.tsx` | span drawer, log line | search, empty | native | Playwright | Complete |
| TimeRangeProvider, TimeRangePicker | `components/time-range.tsx` | top bar, every ranged view | relative, custom absolute | select, popover | Vitest (`lib/time-range`), Playwright (URL test) | Complete |
| TimeSeriesChart, Sparkline | `components/charts/time-series.tsx` | services, service detail | empty, theme change, data-table toggle, text summary | table toggle button | Playwright | Complete |
| DataTable | `components/data-table.tsx` | services, operations, trace results | sorted, empty, mobile column hiding | sortable headers are buttons | Playwright | Complete |
| ApiKeys, CreateKeyForm, NewKeySecret, OtlpSnippet | `components/api-keys/api-keys.tsx` | API keys, onboarding | empty, created (secret shown once), revoke confirm | native | Playwright | Complete |
| Waterfall, Minimap | `features/traces/waterfall.tsx` | trace detail | collapse, critical path, narrow stacked mode, 5,000 spans | tree with arrows, Home, End, Enter | Vitest (`lib/waterfall`), Playwright | Complete |
| ScatterPlot | `features/traces/scatter-plot.tsx` | trace search | empty, brush selection | points are links | Playwright | Complete |
| SpanDrawer | `features/traces/span-drawer.tsx` | trace detail | attributes, events, resource, logs (truncated notice) | tabs | Playwright | Complete |
| LogLine | `features/logs/log-line.tsx` | logs, span drawer | expanded, fresh (live), narrow wrap | expand button | Playwright | Complete |
| LogHistogram | `features/logs/histogram.tsx` | logs | empty, zoom, data table | bars are buttons | Playwright | Complete |
| ServiceMap, EdgeList | `features/map/service-map.tsx` | service map | graph, list, focus, vertical below 768 px | nodes are buttons; list view | Playwright | Complete |

Components still to be built: the alert rule editor and settings forms (Phase 6). They are tracked in `docs/FILE_IMPLEMENTATION_PLAN.md`.
