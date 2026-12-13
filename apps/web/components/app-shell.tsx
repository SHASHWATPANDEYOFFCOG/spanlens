"use client";

import { LogOut } from "lucide-react";
import Link from "next/link";
import { useRouter } from "next/navigation";
import { useEffect } from "react";
import { useSession } from "@/components/auth/session-provider";
import { LoadingState } from "@/components/states";
import { ThemeToggle } from "@/components/theme-toggle";
import { Button } from "@/components/ui/button";
import { logout } from "@/lib/api";

/** Signed-in layout: redirects to /login without a session, shows workspace and user. */
export function AppShell({ children }: { children: React.ReactNode }) {
  const state = useSession();
  const router = useRouter();

  useEffect(() => {
    if (state.status === "anonymous") router.replace("/login");
  }, [state.status, router]);

  if (state.status !== "authenticated") return <LoadingState label="Checking your session" />;
  const { session } = state;

  async function onLogout() {
    try {
      await logout();
    } finally {
      router.replace("/login");
    }
  }

  return (
    <div className="flex min-h-dvh flex-col">
      <header className="flex h-12 items-center gap-4 border-b px-4">
        <Link href="/settings/api-keys" className="font-semibold tracking-tight">
          Spanlens
        </Link>
        <span className="text-sm text-foreground-secondary" title={`Workspace slug: ${session.tenant.slug}`}>
          {session.tenant.name}
        </span>
        <div className="ml-auto flex items-center gap-2">
          <span className="text-sm text-muted-foreground">
            {session.user.email} · {session.role}
          </span>
          <ThemeToggle />
          <Button variant="ghost" size="sm" onClick={onLogout}>
            <LogOut aria-hidden />
            Sign out
          </Button>
        </div>
      </header>
      <main className="flex-1 px-6 py-6">{children}</main>
    </div>
  );
}
