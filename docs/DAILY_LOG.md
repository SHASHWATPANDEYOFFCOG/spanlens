# Daily log

Every check listed here was run on the day it is logged. Where a step could not run on this machine, the entry says so.

## 2026-12-14

### Backend

- **API contract and queries.**
  - Added the OpenAPI contract (`docs/api/openapi.yaml`) and trace assembly (`internal/traces`: tree, clock-skew correction, critical path).
  - Added ClickHouse read queries with per-query limits, and wired them into the API.
- **Checks:**
  - `go vet ./...` and `go vet -tags integration ./...`: clean.
  - `golangci-lint run` with and without the integration tag: 0 issues.
  - `go test -count=1 ./...`: all packages pass.
- **Not run:** the ClickHouse integration tests (`-tags integration`), because there is no ClickHouse on this machine. They compile and are vetted.

### Frontend

- **Built:** the design system (layout and severity tokens), the shared components, and the Services, service detail, Traces, trace detail, Logs, Service map and Onboarding pages.
- **Checks:**
  - `tsc --noEmit`: clean.
  - ESLint: 0 errors, 2 accepted warnings (see `UI_CONSISTENCY_AUDIT.md`).
  - Vitest: 48 tests pass.
  - `next build`: succeeds.
  - Playwright: 18 tests pass against a mocked API.
- **Visual QA:**
  - Inspected 16 captures by eye and fixed 8 defects. Details are in `UI_CONSISTENCY_AUDIT.md`.
  - Re-ran the suite after the fixes: 18 pass.
- **Benchmark:** recorded the 5,000-span waterfall frame times in `benchmarks/frontend.md`.

### Open

- **Phase 6:** alerts and settings endpoints, and their pages.
- **Infrastructure:** web Dockerfile, Prometheus and Grafana, Caddy, and release and bench workflows.
- **Docs:** architecture, database, security, scaling, deploy, runbooks.
- **Blocked here:** going live needs a VM, a domain and Docker, which this machine does not have.
