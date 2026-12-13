/**
 * Client for the Spanlens API.
 *
 * The access token lives only in memory (never in localStorage, where any
 * injected script could read it). The refresh token is an HttpOnly cookie the
 * browser sends to /api/v1/auth/* automatically. On a 401 the client refreshes
 * once and retries; concurrent callers share one refresh request.
 */

export const API_URL = (process.env.NEXT_PUBLIC_API_URL ?? "http://localhost:8080").replace(/\/$/, "");

export type Role = "viewer" | "developer" | "admin" | "owner";

export interface Session {
  access_token: string;
  token_type: "Bearer";
  expires_at: string;
  user: { id: string; email: string };
  tenant: { id: string; name: string; slug: string };
  role: Role;
}

interface ProblemBody {
  type?: string;
  title?: string;
  status?: number;
  detail?: string;
  request_id?: string;
  errors?: { field: string; message: string }[];
}

/** An RFC 9457 problem returned by the API, or a network failure (status 0). */
export class ApiError extends Error {
  readonly status: number;
  readonly type: string;
  readonly title: string;
  readonly detail?: string;
  readonly requestId?: string;
  readonly fieldErrors: { field: string; message: string }[];

  constructor(status: number, body: ProblemBody) {
    super(body.detail ?? body.title ?? `Request failed with status ${status}`);
    this.name = "ApiError";
    this.status = status;
    this.type = body.type ?? "about:blank";
    this.title = body.title ?? "Request failed";
    this.detail = body.detail;
    this.requestId = body.request_id;
    this.fieldErrors = body.errors ?? [];
  }

  /** The message for one form field, if the API rejected it. */
  fieldError(field: string): string | undefined {
    return this.fieldErrors.find((e) => e.field === field)?.message;
  }
}

let accessToken: string | null = null;
let refreshInFlight: Promise<Session | null> | null = null;
const listeners = new Set<(s: Session | null) => void>();

/** Subscribe to session changes (login, refresh, logout, expiry). */
export function onSessionChange(fn: (s: Session | null) => void): () => void {
  listeners.add(fn);
  return () => listeners.delete(fn);
}

function setSession(s: Session | null) {
  accessToken = s?.access_token ?? null;
  listeners.forEach((fn) => fn(s));
}

async function parseError(res: Response): Promise<ApiError> {
  let body: ProblemBody = {};
  try {
    body = (await res.json()) as ProblemBody;
  } catch {
    // Not JSON (a proxy error page, for example).
  }
  if (!body.request_id) body.request_id = res.headers.get("X-Request-ID") ?? undefined;
  return new ApiError(res.status, body);
}

async function send(path: string, init: RequestInit, token: string | null, fetchImpl: typeof fetch): Promise<Response> {
  const headers = new Headers(init.headers);
  if (init.body !== undefined && !headers.has("Content-Type")) headers.set("Content-Type", "application/json");
  if (token) headers.set("Authorization", `Bearer ${token}`);
  try {
    return await fetchImpl(`${API_URL}${path}`, { ...init, headers, credentials: "include" });
  } catch {
    throw new ApiError(0, { title: "Network error", detail: `Could not reach the Spanlens API at ${API_URL}.` });
  }
}

/**
 * Exchanges the refresh cookie for a new session. Returns null when there is
 * no valid session. Concurrent calls share one request, because a second
 * use of the same refresh token would be rejected.
 */
export function refreshSession(fetchImpl: typeof fetch = fetch): Promise<Session | null> {
  refreshInFlight ??= (async () => {
    try {
      const res = await send("/api/v1/auth/refresh", { method: "POST" }, null, fetchImpl);
      if (res.status === 401) {
        setSession(null);
        return null;
      }
      if (!res.ok) throw await parseError(res);
      const s = (await res.json()) as Session;
      setSession(s);
      return s;
    } finally {
      refreshInFlight = null;
    }
  })();
  return refreshInFlight;
}

export interface RequestOptions extends Omit<RequestInit, "body"> {
  json?: unknown;
  fetchImpl?: typeof fetch;
}

/** Calls the API and returns the parsed JSON body (undefined for 204). */
export async function api<T>(path: string, opts: RequestOptions = {}): Promise<T> {
  const { json, fetchImpl = fetch, ...init } = opts;
  const req: RequestInit = { ...init, body: json === undefined ? undefined : JSON.stringify(json) };

  let res = await send(path, req, accessToken, fetchImpl);
  if (res.status === 401 && !path.startsWith("/api/v1/auth/")) {
    const s = await refreshSession(fetchImpl);
    if (s) res = await send(path, req, s.access_token, fetchImpl);
  }
  if (!res.ok) throw await parseError(res);
  if (res.status === 204) return undefined as T;
  return (await res.json()) as T;
}

/**
 * Opens a streaming GET (Server-Sent Events) with the in-memory access
 * token, refreshing once on 401. Returns the open response; read its body
 * with readSSE from lib/sse.
 */
export async function apiStream(path: string, signal: AbortSignal, fetchImpl: typeof fetch = fetch): Promise<Response> {
  const init: RequestInit = { method: "GET", headers: { Accept: "text/event-stream" }, signal };
  let res = await send(path, init, accessToken, fetchImpl);
  if (res.status === 401) {
    const s = await refreshSession(fetchImpl);
    if (s) res = await send(path, init, s.access_token, fetchImpl);
  }
  if (!res.ok) throw await parseError(res);
  return res;
}

export async function login(email: string, password: string, fetchImpl?: typeof fetch): Promise<Session> {
  const s = await api<Session>("/api/v1/auth/login", { method: "POST", json: { email, password }, fetchImpl });
  setSession(s);
  return s;
}

export async function signup(email: string, password: string, tenantName: string, fetchImpl?: typeof fetch): Promise<Session> {
  const s = await api<Session>("/api/v1/auth/signup", {
    method: "POST",
    json: { email, password, tenant_name: tenantName },
    fetchImpl,
  });
  setSession(s);
  return s;
}

export async function logout(fetchImpl?: typeof fetch): Promise<void> {
  try {
    await api<void>("/api/v1/auth/logout", { method: "POST", fetchImpl });
  } finally {
    setSession(null);
  }
}

/** Test helper: forget the in-memory session. */
export function resetForTests() {
  accessToken = null;
  refreshInFlight = null;
  listeners.clear();
}
