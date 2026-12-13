# File implementation plan

Status values:

- **Pending:** not started.
- **In progress:** being written.
- **Complete:** written and checked by the commands in the Tests column on this machine.
- **Blocked:** needs infrastructure that this machine does not have.

The status means only what the Tests column shows; written code alone does not count as Complete.

## Frontend (`apps/web`)

The app is organised by feature. Shared primitives live in `components/ui`, and shared app-level components such as layout, states, charts and time are in `components/`. Feature folders sit under `features/<name>/` and hold API hooks, view components and pure helpers. Pages in `app/` are thin: they set metadata and render one feature view inside `Suspense`.

| File | Responsibility | Status | Dependencies | Tests | Issues |
| --- | --- | --- | --- | --- | --- |
| `lib/api.ts` | HTTP client, session refresh, RFC 9457 errors, `apiStream` for SSE | Complete | — | `lib/api.test.ts` | — |
| `lib/api-types.ts` | TypeScript types mirroring `docs/api/openapi.yaml` | Complete | OpenAPI | `tsc` | Hand-written; must be kept in step with the OpenAPI file and the Go JSON tags |
| `lib/format.ts` | Duration, number, rate, time and severity formatting | Complete | — | Vitest (`lib/lib.test.ts`) | — |
| `lib/time-range.ts` | Relative and absolute ranges, URL encoding, chart step | Complete | — | Vitest | — |
| `lib/sse.ts` | SSE parser over `fetch` streams (EventSource cannot send `Authorization`) | Complete | — | Vitest | — |
| `lib/waterfall.ts` | Row building, collapse, bar geometry, axis ticks | Complete | — | Vitest | — |
| `lib/use-media.ts` | Media-query hook shared by the waterfall and the map | Complete | — | Playwright (390 px) | — |
| `lib/tokens.ts`, `app/tokens.css` | Design tokens, layout dimensions, severity colours | Complete | — | `lib/tokens.test.ts`; contrast checked to ≥ 4.5:1 | — |
| `components/*` | Shared components (see `COMPONENT_INVENTORY.md`) | Complete | tokens | Playwright | — |
| `features/onboarding/*` | Key creation, SDK snippets, first-span indicator | Complete | `/onboarding/status` | Playwright | — |
| `features/services/*` | Services table, service detail with synced RED charts | Complete | `/services`, `/metrics/red`, `/service-map` | Playwright | — |
| `features/traces/*` | Search, scatter, results, waterfall, span drawer | Complete | `/traces`, `/traces/{id}`, `/traces/{id}/logs` | Vitest, Playwright | — |
| `features/logs/*` | Search, histogram, virtualized list, live tail | Complete | `/logs`, `/logs/histogram`, `/logs/tail` | Playwright | — |
| `features/map/*` | elkjs layered map plus list view | Complete | `/service-map` | Playwright | — |
| `features/settings/*` | Retention, sampling, quotas | Blocked on backend endpoints (Phase 6) | — | — | — |
| `features/alerts/*` | Rules, editor, history | Blocked on backend (Phase 6) | — | — | — |
| `e2e/*.spec.ts`, `playwright.config.ts` | Navigation, states, axe, screenshots at 6 widths in both themes | Complete (mocked API) | @playwright/test | 18 tests passing | Runs against a labelled test fixture, not the real API. An end-to-end run against the stack needs ClickHouse and Redpanda (CI or a VM) |
| `public/*.svg` | Scaffold leftovers | Remove | — | grep shows no references | — |

## Backend

| File | Responsibility | Status | Tests | Issues |
| --- | --- | --- | --- | --- |
| `internal/chstore/queries.go` | ClickHouse reads | Compiles only | `query_integration_test.go` (CI) | Blocked: no ClickHouse here |
| `internal/alerts/*` | State machine, evaluator, notifier | Pending (Phase 6) | Unit table tests | — |
| `db/postgres/migrations/00002_alerts.sql` | Alert tables, saved queries | Pending (Phase 6) | Applied twice | — |
| `internal/settings/*` | Retention, sampling, quota endpoints | Pending (Phase 6) | Unit + integration | — |
| `deploy/docker/web.Dockerfile`, compose `web` service | Serve the frontend | Pending (Phase 4) | CI images job | No Docker here |
| `deploy/compose/docker-compose.prod.yml`, `Caddyfile` | TLS deployment | Pending (Phase 4) | — | Needs a VM and a domain |
