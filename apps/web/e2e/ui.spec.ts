import AxeBuilder from "@axe-core/playwright";
import { expect, test, type Page } from "@playwright/test";
import { FIXTURE_NOW, mockApi } from "./fixtures";

// Time ranges resolve against the browser clock; pin it to the fixtures' "now".
async function prepare(page: Page, mode: Parameters<typeof mockApi>[1] = "data", traceSize = 0) {
  await page.clock.setFixedTime(new Date(FIXTURE_NOW));
  await mockApi(page, mode, { traceSize });
}

const pages = [
  { path: "/services", heading: "Services", name: "services" },
  { path: "/services/checkout", heading: "checkout", name: "service-detail" },
  { path: "/traces", heading: "Traces", name: "traces" },
  { path: "/traces/4bf92f3577b34da6a3ce929d0e0e4736", heading: "POST /checkout", name: "trace" },
  { path: "/logs", heading: "Logs", name: "logs" },
  { path: "/map", heading: "Service map", name: "map" },
  { path: "/onboarding", heading: "Send telemetry", name: "onboarding" },
  { path: "/alerts", heading: "Alerts", name: "alerts" },
  { path: "/settings/api-keys", heading: "Settings", name: "api-keys" },
  { path: "/settings/retention", heading: "Settings", name: "settings-retention" },
  { path: "/settings/sampling", heading: "Settings", name: "settings-sampling" },
  { path: "/settings/quotas", heading: "Settings", name: "settings-quotas" },
  { path: "/settings/members", heading: "Settings", name: "settings-members" },
];

async function axe(page: Page) {
  const r = await new AxeBuilder({ page }).withTags(["wcag2a", "wcag2aa", "wcag21aa"]).analyze();
  const serious = r.violations.filter((v) => v.impact === "serious" || v.impact === "critical");
  expect(serious.map((v) => `${v.id}: ${v.nodes.map((n) => n.target.join(" ")).join(", ")}`)).toEqual([]);
}

for (const p of pages) {
  test(`${p.name}: renders with data, passes axe`, async ({ page }) => {
    await prepare(page);
    await page.goto(p.path);
    await expect(page.getByRole("heading", { level: 1 })).toContainText(p.heading);
    await expect(page.locator('[role="status"]')).toHaveCount(0, { timeout: 10_000 });
    await axe(page);
  });
}

for (const theme of ["dark", "light"] as const) {
  test(`screenshots (${theme})`, async ({ page }) => {
    test.setTimeout(240_000);
    await prepare(page);
    if (theme === "light") await page.addInitScript(() => localStorage.setItem("spanlens-theme", "light"));
    for (const width of [1920, 1440, 1280, 1024, 768, 390]) {
      await page.setViewportSize({ width, height: width < 500 ? 844 : width < 800 ? 1024 : 900 });
      for (const p of pages) {
        await page.goto(p.path);
        await expect(page.getByRole("heading", { level: 1 })).toBeVisible();
        await expect(page.locator('[role="status"]')).toHaveCount(0, { timeout: 10_000 });
        // No horizontal page overflow at any width.
        const overflow = await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth);
        expect(overflow, `${p.path} at ${width}px overflows horizontally`).toBeLessThanOrEqual(0);
        await page.screenshot({ path: `e2e/screenshots/${theme}/${p.name}-${width}.png`, fullPage: true });
      }
    }
  });
}

test("empty states teach the next step", async ({ page }) => {
  await prepare(page, "empty");
  await page.goto("/services");
  await expect(page.getByText("No services in this time range")).toBeVisible();
  await expect(page.getByRole("link", { name: "Send telemetry" })).toBeVisible();
  await page.goto("/traces");
  await expect(page.getByText("No traces in this time range")).toBeVisible();
  await page.goto("/onboarding");
  await expect(page.getByText(/Waiting for the first span/)).toBeVisible();
  await expect(page.getByText(/OTEL_EXPORTER_OTLP_ENDPOINT=/).first()).toBeVisible();
  await page.screenshot({ path: "e2e/screenshots/dark/onboarding-empty-1440.png", fullPage: true });
  await axe(page);
});

test("errors show the problem and request ID", async ({ page }) => {
  await prepare(page, "error");
  await page.goto("/traces");
  const alert = page.getByRole("alert").first();
  await expect(alert).toContainText("Storage unavailable");
  await expect(alert).toContainText("req-fixture-1");
  await expect(alert.getByRole("button", { name: "Try again" })).toBeVisible();
  await page.screenshot({ path: "e2e/screenshots/dark/traces-error-1440.png", fullPage: true });
});

test("waterfall is keyboard operable and opens the span drawer", async ({ page }) => {
  await prepare(page);
  await page.goto("/traces/4bf92f3577b34da6a3ce929d0e0e4736");
  const tree = page.getByRole("tree");
  await tree.focus();
  await page.keyboard.press("ArrowDown"); // GET session
  await page.keyboard.press("ArrowDown"); // POST /pay
  await page.keyboard.press("ArrowLeft"); // collapse POST /pay
  await expect(page.getByRole("treeitem", { name: /inventory\.reserve/ })).toHaveCount(0);
  await page.keyboard.press("ArrowRight"); // expand again
  await page.keyboard.press("ArrowDown"); // SELECT orders
  await page.keyboard.press("ArrowDown"); // inventory.reserve
  await page.keyboard.press("Enter");
  const drawer = page.getByRole("dialog");
  await expect(drawer).toContainText("inventory.reserve");
  await expect(drawer).toContainText("timeout waiting for row lock");
  await drawer.getByRole("tab", { name: /Logs/ }).click();
  await expect(drawer.getByText(/row lock wait exceeded/).first()).toBeVisible();
  await page.screenshot({ path: "e2e/screenshots/dark/trace-drawer-1440.png" });
  await axe(page);
  await page.keyboard.press("Escape");
  await expect(drawer).toHaveCount(0);
  await expect(tree).toBeFocused();
});

test("waterfall renders a 5,000-span trace", async ({ page }) => {
  await prepare(page, "data", 5000);
  await page.goto("/traces/4bf92f3577b34da6a3ce929d0e0e4736");
  await expect(page.getByRole("tree")).toBeVisible();
  // Virtualized: only the rows in view are in the DOM.
  const rendered = await page.getByRole("treeitem").count();
  expect(rendered).toBeLessThan(80);
  const frames = await page.evaluate(async () => {
    const el = document.querySelector('[role="tree"]') as HTMLElement;
    const times: number[] = [];
    let last = performance.now();
    for (let i = 0; i < 60; i++) {
      el.scrollTop += 400;
      await new Promise((r) => requestAnimationFrame(r));
      const now = performance.now();
      times.push(now - last);
      last = now;
    }
    times.sort((a, b) => a - b);
    return { p50: times[30], p95: times[57], max: times[59] };
  });
  console.log(`5,000-span waterfall scroll frame times (ms): ${JSON.stringify(frames)}`);
  await page.screenshot({ path: "e2e/screenshots/dark/trace-5000-1440.png" });
});

test("theme toggle switches and persists", async ({ page }) => {
  await prepare(page);
  await page.goto("/services");
  await expect(page.locator("html")).toHaveClass(/dark/);
  await page.getByRole("button", { name: "Switch to light theme" }).click();
  await expect(page.locator("html")).not.toHaveClass(/dark/);
  await page.reload();
  await expect(page.locator("html")).not.toHaveClass(/dark/);
});

test("trace search filters live in the URL", async ({ page }) => {
  await prepare(page);
  await page.goto("/traces");
  await page.getByLabel("Status").selectOption("error");
  await page.getByLabel("Attribute (key=value)").fill("http.route=/checkout");
  await page.getByLabel("Attribute (key=value)").press("Enter");
  await page.getByRole("button", { name: "Search" }).click();
  await expect(page).toHaveURL(/status=error/);
  await expect(page).toHaveURL(/attr\.http\.route=%2Fcheckout/);
  await page.getByRole("link", { name: /POST \/checkout/ }).first().click();
  await expect(page).toHaveURL(/\/traces\/[0-9a-f]{32}/);
});

test("mobile navigation opens and closes", async ({ page }) => {
  await prepare(page);
  await page.setViewportSize({ width: 390, height: 844 });
  await page.goto("/services");
  await page.getByRole("button", { name: "Open navigation" }).click();
  await page.getByRole("dialog").getByRole("link", { name: "Logs" }).click();
  await expect(page).toHaveURL(/\/logs/);
  await expect(page.getByRole("dialog")).toHaveCount(0);
});

test("live tail shows arrivals", async ({ page }) => {
  await prepare(page);
  await page.goto("/logs");
  await page.getByRole("button", { name: "Live tail" }).click();
  await expect(page.getByRole("list", { name: "Log records" }).getByText(/handled request|reserve failed/).first()).toBeVisible();
});

test("alert rule: create shows the secret once, test measures, history filters", async ({ page }) => {
  await prepare(page);
  await page.goto("/alerts");
  await expect(page.getByRole("row", { name: /Checkout p95 latency/ })).toBeVisible();

  await page.getByRole("button", { name: "New rule" }).first().click();
  const drawer = page.getByRole("dialog");
  await drawer.getByLabel("Name").fill("Checkout errors");
  await drawer.getByLabel("Measure", { exact: true }).selectOption("error_rate");
  await drawer.getByLabel("Service", { exact: true }).fill("checkout");
  await drawer.getByLabel("Webhook URL").fill("https://hooks.example.com/spanlens");
  await expect(drawer.getByRole("region", { name: "Preview" })).toBeVisible();
  await page.screenshot({ path: "e2e/screenshots/dark/alerts-editor-1440.png" });
  await axe(page);
  const created = page.waitForRequest((r) => r.url().endsWith("/api/v1/alert-rules") && r.method() === "POST");
  await drawer.getByRole("button", { name: "Create rule" }).click();
  const body = (await created).postDataJSON();
  expect(body).toMatchObject({ name: "Checkout errors", kind: "error_rate", service: "checkout", threshold: 0.05 });
  await expect(page.getByText("Save this signing secret now")).toBeVisible();
  await page.getByRole("button", { name: "I have saved it" }).click();
  await expect(page.getByText("Save this signing secret now")).toHaveCount(0);

  await page.getByRole("button", { name: "Test Checkout p95 latency" }).click();
  await page.getByRole("button", { name: "Measure now" }).click();
  await expect(page.getByRole("dialog")).toContainText("912ms");
  await page.keyboard.press("Escape");

  const history = page.getByRole("list", { name: "State changes" });
  await expect(history.getByRole("listitem")).toHaveCount(3);
  await page.getByLabel("Rule", { exact: true }).selectOption({ label: "Payments error rate" });
  await expect(history.getByRole("listitem")).toHaveCount(1);
  await expect(history).toContainText("Payments error rate");
});

test("settings: sampling saves in API units", async ({ page }) => {
  await prepare(page);
  await page.goto("/settings/sampling");
  await expect(page.getByRole("link", { name: "Sampling" })).toHaveAttribute("aria-current", "page");
  await expect(page.getByRole("link", { name: "Settings" })).toHaveAttribute("aria-current", "page");
  await page.getByLabel("Base rate (% of other traces kept)").fill("25");
  const saved = page.waitForRequest((r) => r.url().endsWith("/api/v1/settings/sampling") && r.method() === "PUT");
  await page.getByRole("button", { name: "Save" }).click();
  expect((await saved).postDataJSON()).toEqual({ base_rate: 0.25, decision_wait_ms: 10000, slow_threshold_ms: { checkout: 1500, "frontend-api": 2000 } });
  await expect(page.getByRole("status").filter({ hasText: "Saved" })).toBeVisible();
});
