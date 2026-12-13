import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { cleanup, fireEvent, render, screen, within } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { resetForTests, type Role } from "@/lib/api";
import { ApiKeys, type ApiKey } from "./api-keys";

let role: Role = "owner";
vi.mock("@/components/auth/session-provider", () => ({
  useSession: () => ({
    status: "authenticated",
    session: { user: { id: "u", email: "a@example.com" }, tenant: { id: "t", name: "Acme", slug: "acme" }, role },
  }),
}));

const key = (over: Partial<ApiKey> = {}): ApiKey => ({
  id: "k1",
  name: "checkout-prod",
  kind: "ingest",
  prefix: "0a1b2c3d",
  created_by: "u",
  created_at: "2026-12-01T10:00:00Z",
  last_used_at: null,
  revoked_at: null,
  ...over,
});

const json = (status: number, body: unknown) => new Response(JSON.stringify(body), { status });

function renderPage() {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={qc}>
      <ApiKeys />
    </QueryClientProvider>,
  );
}

describe("ApiKeys", () => {
  beforeEach(() => {
    resetForTests();
    role = "owner";
  });
  afterEach(() => {
    cleanup();
    vi.unstubAllGlobals();
  });

  it("teaches the OTLP settings when there are no keys", async () => {
    vi.stubGlobal("fetch", vi.fn(async () => json(200, { api_keys: [] })));
    renderPage();
    expect(await screen.findByText("No API keys yet")).toBeTruthy();
    expect(screen.getByText(/OTEL_EXPORTER_OTLP_HEADERS/)).toBeTruthy();
  });

  it("shows the error with its request ID and offers a retry", async () => {
    vi.stubGlobal(
      "fetch",
      vi.fn(async () => json(500, { title: "Internal Server Error", status: 500, request_id: "req-500" })),
    );
    renderPage();
    const alert = await screen.findByRole("alert");
    expect(alert.textContent).toContain("req-500");
    expect(within(alert).getByRole("button", { name: "Try again" })).toBeTruthy();
  });

  it("shows a new key's secret once, then hides it", async () => {
    const created = key({ id: "k2", name: "ci" });
    const secret = "sl_ingest_0a1b2c3d_" + "f".repeat(48); // gitleaks:allow (fake key built for this test)
    let listed: ApiKey[] = [];
    const fetchMock = vi.fn(async (_url: string, init?: RequestInit) => {
      if (init?.method === "POST") {
        listed = [created];
        return json(201, { api_key: created, secret });
      }
      return json(200, { api_keys: listed });
    });
    vi.stubGlobal("fetch", fetchMock);
    renderPage();
    await screen.findByText("No API keys yet");

    fireEvent.change(screen.getByLabelText("Name"), { target: { value: "ci" } });
    fireEvent.click(screen.getByRole("button", { name: "Create key" }));

    expect((await screen.findByTestId("new-key-secret")).textContent).toBe(secret);
    expect(await screen.findByRole("cell", { name: "ci" })).toBeTruthy();
    // The table shows only the prefix.
    expect(screen.getByText("sl_ingest_0a1b2c3d_…")).toBeTruthy();

    fireEvent.click(screen.getByRole("button", { name: "I have saved the key" }));
    expect(screen.queryByTestId("new-key-secret")).toBeNull();
    expect(screen.queryByText(secret, { exact: false })).toBeNull();
  });

  it("asks for confirmation before revoking", async () => {
    const fetchMock = vi.fn(async (_url: string, init?: RequestInit) =>
      init?.method === "DELETE" ? new Response(null, { status: 204 }) : json(200, { api_keys: [key()] }),
    );
    vi.stubGlobal("fetch", fetchMock);
    renderPage();
    fireEvent.click(await screen.findByRole("button", { name: "Revoke key checkout-prod" }));
    expect(fetchMock.mock.calls.some(([, i]) => i?.method === "DELETE")).toBe(false);
    fireEvent.click(screen.getByRole("button", { name: "Revoke" }));
    await vi.waitFor(() => expect(fetchMock.mock.calls.some(([u, i]) => i?.method === "DELETE" && u.endsWith("/api/v1/api-keys/k1"))).toBe(true));
  });

  it("does not call the API for non-admins", async () => {
    role = "developer";
    const fetchMock = vi.fn();
    vi.stubGlobal("fetch", fetchMock);
    renderPage();
    expect(screen.getByText("Only admins can manage API keys")).toBeTruthy();
    expect(fetchMock).not.toHaveBeenCalled();
  });
});
