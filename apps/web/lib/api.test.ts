import { afterEach, describe, expect, it, vi } from "vitest";
import { ApiError, api, login, refreshSession, resetForTests, type Session } from "./api";

const session: Session = {
  access_token: "tok-1",
  token_type: "Bearer",
  expires_at: "2026-12-13T10:15:00Z",
  user: { id: "u1", email: "dev@example.com" },
  tenant: { id: "t1", name: "Acme", slug: "acme-abc123" },
  role: "owner",
};

const json = (status: number, body: unknown, headers: Record<string, string> = {}) =>
  new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json", ...headers } });

afterEach(() => resetForTests());

describe("api", () => {
  it("parses RFC 9457 problems into ApiError", async () => {
    const fetchImpl = vi.fn(async () =>
      json(422, {
        type: "/problems/validation",
        title: "Invalid input",
        status: 422,
        request_id: "req-123",
        errors: [{ field: "name", message: "must be 1 to 100 characters" }],
      }),
    );
    const err = await api<never>("/api/v1/api-keys", { method: "POST", json: {}, fetchImpl }).catch((e: unknown) => e as ApiError);
    expect(err).toBeInstanceOf(ApiError);
    expect(err.status).toBe(422);
    expect(err.requestId).toBe("req-123");
    expect(err.fieldError("name")).toBe("must be 1 to 100 characters");
  });

  it("falls back to the X-Request-ID header when the body is not JSON", async () => {
    const fetchImpl = vi.fn(async () => new Response("Bad Gateway", { status: 502, headers: { "X-Request-ID": "edge-9" } }));
    const err = await api<never>("/x", { fetchImpl }).catch((e: unknown) => e as ApiError);
    expect(err.status).toBe(502);
    expect(err.requestId).toBe("edge-9");
  });

  it("reports network failures as status 0", async () => {
    const fetchImpl = vi.fn(async () => {
      throw new TypeError("Failed to fetch");
    });
    const err = await api<never>("/x", { fetchImpl }).catch((e: unknown) => e as ApiError);
    expect(err).toBeInstanceOf(ApiError);
    expect(err.status).toBe(0);
  });

  it("sends the access token after login", async () => {
    const fetchImpl = vi.fn(async (url: RequestInfo | URL) =>
      String(url).endsWith("/auth/login") ? json(200, session) : json(200, { ok: true }),
    );
    await login("dev@example.com", "a long enough password", fetchImpl);
    await api("/api/v1/api-keys", { fetchImpl });
    const headers = new Headers((fetchImpl.mock.calls[1] as unknown as [string, RequestInit])[1].headers);
    expect(headers.get("Authorization")).toBe("Bearer tok-1");
  });

  it("refreshes once on 401 and retries with the new token", async () => {
    let calls = 0;
    const fetchImpl = vi.fn(async (url: RequestInfo | URL, init?: RequestInit) => {
      const u = String(url);
      if (u.endsWith("/auth/refresh")) return json(200, { ...session, access_token: "tok-2" });
      calls++;
      const auth = new Headers(init?.headers).get("Authorization");
      return auth === "Bearer tok-2" ? json(200, { keys: [] }) : json(401, { title: "Unauthorized" });
    });
    await expect(api("/api/v1/api-keys", { fetchImpl })).resolves.toEqual({ keys: [] });
    expect(calls).toBe(2);
  });

  it("shares one refresh between concurrent callers", async () => {
    const fetchImpl = vi.fn(async () => json(200, session));
    await Promise.all([refreshSession(fetchImpl), refreshSession(fetchImpl), refreshSession(fetchImpl)]);
    expect(fetchImpl).toHaveBeenCalledTimes(1);
  });

  it("returns null when the refresh cookie is missing or revoked", async () => {
    const fetchImpl = vi.fn(async () => json(401, { title: "Unauthorized" }));
    await expect(refreshSession(fetchImpl)).resolves.toBeNull();
  });
});
