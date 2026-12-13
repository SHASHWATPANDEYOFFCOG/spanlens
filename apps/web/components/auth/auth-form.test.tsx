import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { resetForTests } from "@/lib/api";
import { AuthForm } from "./auth-form";

const replace = vi.fn();
vi.mock("next/navigation", () => ({ useRouter: () => ({ replace }) }));

function problem(status: number, body: object) {
  return new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/problem+json" } });
}

describe("AuthForm", () => {
  beforeEach(() => {
    resetForTests();
    replace.mockReset();
  });
  afterEach(() => {
    cleanup();
    vi.unstubAllGlobals();
  });

  it("shows the API's field error next to the field it belongs to", async () => {
    vi.stubGlobal(
      "fetch",
      vi.fn(async () =>
        problem(422, {
          title: "Validation failed",
          status: 422,
          request_id: "req-123",
          errors: [{ field: "password", message: "must be at least 12 characters" }],
        }),
      ),
    );
    render(<AuthForm mode="signup" />);
    fireEvent.change(screen.getByLabelText("Workspace name"), { target: { value: "Acme" } });
    fireEvent.change(screen.getByLabelText("Email"), { target: { value: "a@example.com" } });
    fireEvent.change(screen.getByLabelText("Password"), { target: { value: "short" } });
    fireEvent.click(screen.getByRole("button", { name: "Create workspace" }));

    const msg = await screen.findByText("must be at least 12 characters");
    expect(screen.getByLabelText("Password").getAttribute("aria-invalid")).toBe("true");
    expect(screen.getByLabelText("Password").getAttribute("aria-describedby")).toBe(msg.id);
    expect(replace).not.toHaveBeenCalled();
  });

  it("shows a general error with its request ID", async () => {
    vi.stubGlobal(
      "fetch",
      vi.fn(async () => problem(401, { title: "Unauthorized", status: 401, detail: "Invalid email or password.", request_id: "req-abc" })),
    );
    render(<AuthForm mode="login" />);
    fireEvent.change(screen.getByLabelText("Email"), { target: { value: "a@example.com" } });
    fireEvent.change(screen.getByLabelText("Password"), { target: { value: "wrong password" } });
    fireEvent.click(screen.getByRole("button", { name: "Sign in" }));

    const alert = await screen.findByRole("alert");
    expect(alert.textContent).toContain("Invalid email or password.");
    expect(alert.textContent).toContain("req-abc");
  });

  it("navigates to the app after signing in", async () => {
    const session = {
      access_token: "t",
      token_type: "Bearer",
      expires_at: new Date().toISOString(),
      user: { id: "u", email: "a@example.com" },
      tenant: { id: "t", name: "Acme", slug: "acme-abc123" },
      role: "owner",
    };
    const fetchMock = vi.fn(async () => new Response(JSON.stringify(session), { status: 200 }));
    vi.stubGlobal("fetch", fetchMock);
    render(<AuthForm mode="login" />);
    fireEvent.change(screen.getByLabelText("Email"), { target: { value: "a@example.com" } });
    fireEvent.change(screen.getByLabelText("Password"), { target: { value: "correct horse battery" } });
    fireEvent.click(screen.getByRole("button", { name: "Sign in" }));

    await waitFor(() => expect(replace).toHaveBeenCalledWith("/settings/api-keys"));
    const [url, init] = fetchMock.mock.calls[0] as unknown as [string, RequestInit];
    expect(url).toMatch(/\/api\/v1\/auth\/login$/);
    expect(JSON.parse(String(init.body))).toEqual({ email: "a@example.com", password: "correct horse battery" });
  });
});
