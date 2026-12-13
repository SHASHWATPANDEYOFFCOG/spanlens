"use client";

import Link from "next/link";
import { useRouter } from "next/navigation";
import { useState } from "react";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { ApiError, login, signup } from "@/lib/api";

type Mode = "login" | "signup";

function Field({
  id,
  label,
  error,
  hint,
  ...props
}: { id: string; label: string; error?: string; hint?: string } & React.ComponentProps<typeof Input>) {
  const describedBy = error ? `${id}-error` : hint ? `${id}-hint` : undefined;
  return (
    <div className="flex flex-col gap-1.5">
      <Label htmlFor={id}>{label}</Label>
      <Input id={id} name={id} aria-invalid={error ? true : undefined} aria-describedby={describedBy} {...props} />
      {error ? (
        <p id={`${id}-error`} className="text-xs text-destructive">
          {error}
        </p>
      ) : hint ? (
        <p id={`${id}-hint`} className="text-xs text-muted-foreground">
          {hint}
        </p>
      ) : null}
    </div>
  );
}

/** Sign-in and sign-up form. Shows the API's field errors next to each field. */
export function AuthForm({ mode }: { mode: Mode }) {
  const router = useRouter();
  const [pending, setPending] = useState(false);
  const [error, setError] = useState<ApiError | null>(null);

  async function onSubmit(e: React.FormEvent<HTMLFormElement>) {
    e.preventDefault();
    const form = new FormData(e.currentTarget);
    const email = String(form.get("email") ?? "");
    const password = String(form.get("password") ?? "");
    setPending(true);
    setError(null);
    try {
      if (mode === "signup") await signup(email, password, String(form.get("tenant_name") ?? ""));
      else await login(email, password);
      router.replace("/settings/api-keys");
    } catch (err) {
      setError(err instanceof ApiError ? err : new ApiError(0, { title: "Unexpected error", detail: String(err) }));
      setPending(false);
    }
  }

  const general = error && error.fieldErrors.length === 0 ? error : null;

  return (
    <form onSubmit={onSubmit} noValidate className="flex flex-col gap-4">
      {mode === "signup" && (
        <Field
          id="tenant_name"
          label="Workspace name"
          autoComplete="organization"
          required
          maxLength={100}
          error={error?.fieldError("tenant_name")}
          hint="Usually your team or company."
        />
      )}
      <Field id="email" label="Email" type="email" autoComplete="email" required error={error?.fieldError("email")} />
      <Field
        id="password"
        label="Password"
        type="password"
        autoComplete={mode === "signup" ? "new-password" : "current-password"}
        required
        minLength={mode === "signup" ? 12 : undefined}
        error={error?.fieldError("password")}
        hint={mode === "signup" ? "At least 12 characters." : undefined}
      />
      {general && (
        <div role="alert" className="rounded-md border border-destructive/40 bg-destructive/5 p-3 text-sm">
          <p className="font-medium text-destructive">{general.title}</p>
          {general.detail && <p className="text-foreground-secondary">{general.detail}</p>}
          {general.requestId && (
            <p className="mt-1 text-xs text-muted-foreground">
              Request ID <code className="font-mono">{general.requestId}</code>
            </p>
          )}
        </div>
      )}
      <Button type="submit" disabled={pending}>
        {pending ? (mode === "signup" ? "Creating workspace…" : "Signing in…") : mode === "signup" ? "Create workspace" : "Sign in"}
      </Button>
      <p className="text-sm text-foreground-secondary">
        {mode === "signup" ? (
          <>
            Already have an account?{" "}
            <Link className="text-primary underline-offset-4 hover:underline" href="/login">
              Sign in
            </Link>
          </>
        ) : (
          <>
            New to Spanlens?{" "}
            <Link className="text-primary underline-offset-4 hover:underline" href="/signup">
              Create a workspace
            </Link>
          </>
        )}
      </p>
    </form>
  );
}
