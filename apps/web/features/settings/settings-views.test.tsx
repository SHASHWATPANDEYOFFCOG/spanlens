import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { resetForTests, type Role } from "@/lib/api";
import { QuotaSettings, SamplingSettings } from "./settings-views";

let role: Role = "admin";
vi.mock("@/components/auth/session-provider", () => ({
  useSession: () => ({
    status: "authenticated",
    session: { user: { id: "u", email: "a@example.com" }, tenant: { id: "t", name: "Acme", slug: "acme" }, role },
  }),
}));

const json = (status: number, body: unknown) => new Response(JSON.stringify(body), { status });

function renderWith(node: React.ReactNode) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(<QueryClientProvider client={qc}>{node}</QueryClientProvider>);
}

const sampling = {
  keep_errors: true,
  slow_threshold_ms: { checkout: 1500 },
  base_rate: 0.1,
  decision_wait_ms: 10000,
  updated_at: "2026-12-01T10:00:00Z",
  applies_within_s: 30,
};

const quotas = {
  spans_per_sec: 5000,
  logs_per_sec: 5000,
  max_payload_bytes: 4194304,
  updated_at: "2026-12-01T10:00:00Z",
  editable: false,
  applies_within_s: 30,
};

describe("settings views", () => {
  beforeEach(() => {
    resetForTests();
    role = "admin";
  });
  afterEach(() => {
    cleanup();
    vi.unstubAllGlobals();
  });

  // The PUT returns a new updated_at, which remounts the form: "Saved" must survive that.
  it("shows sampling in human units and saves it in API units", async () => {
    const fetchMock = vi.fn(async (_u: string, init?: RequestInit) => json(200, init?.method === "PUT" ? { ...sampling, ...JSON.parse(String(init.body)), updated_at: "2026-12-14T12:00:00Z" } : sampling));
    vi.stubGlobal("fetch", fetchMock);
    renderWith(<SamplingSettings />);

    const rate = (await screen.findByLabelText("Base rate (% of other traces kept)")) as HTMLInputElement;
    expect(rate.value).toBe("10");
    expect((screen.getByLabelText("Decision wait (seconds)") as HTMLInputElement).value).toBe("10");
    expect((screen.getByLabelText("Service") as HTMLInputElement).value).toBe("checkout");

    fireEvent.change(rate, { target: { value: "25" } });
    fireEvent.click(screen.getByRole("button", { name: "Add service" }));
    const services = screen.getAllByLabelText("Service") as HTMLInputElement[];
    fireEvent.change(services[1], { target: { value: "payments" } });
    fireEvent.click(screen.getByRole("button", { name: "Save" }));

    await screen.findByText("Saved");
    const put = fetchMock.mock.calls.find(([, i]) => i?.method === "PUT");
    expect(put?.[0]).toMatch(/\/api\/v1\/settings\/sampling$/);
    expect(JSON.parse(String(put?.[1]?.body))).toEqual({
      base_rate: 0.25,
      decision_wait_ms: 10000,
      slow_threshold_ms: { checkout: 1500, payments: 1000 },
    });
  });

  it("shows quotas read-only to admins who are not the owner", async () => {
    vi.stubGlobal("fetch", vi.fn(async () => json(200, quotas)));
    renderWith(<QuotaSettings />);
    const spans = (await screen.findByLabelText("Spans per second")) as HTMLInputElement;
    expect(spans.readOnly).toBe(true);
    expect((screen.getByLabelText("Max request size (MiB)") as HTMLInputElement).value).toBe("4");
    expect(screen.getByText(/Only the workspace owner can change quotas/)).toBeTruthy();
    expect(screen.queryByRole("button", { name: "Save" })).toBeNull();
  });

  it("does not call the API for viewers", () => {
    role = "viewer";
    const fetchMock = vi.fn();
    vi.stubGlobal("fetch", fetchMock);
    renderWith(<QuotaSettings />);
    expect(fetchMock).not.toHaveBeenCalled();
  });
});
