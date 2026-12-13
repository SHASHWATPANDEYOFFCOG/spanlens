"use client";

import { ShieldAlert } from "lucide-react";
import Link from "next/link";
import { usePathname } from "next/navigation";
import { useEffect, useRef } from "react";
import { useSession } from "@/components/auth/session-provider";
import { PageContainer, PageHeader } from "@/components/layout";
import { EmptyState } from "@/components/states";
import { cn } from "@/lib/utils";

const TABS = [
  { href: "/settings/api-keys", label: "API keys" },
  { href: "/settings/retention", label: "Retention" },
  { href: "/settings/sampling", label: "Sampling" },
  { href: "/settings/quotas", label: "Quotas" },
  { href: "/settings/members", label: "Members" },
];

/** Shared frame for every settings page: header, tab links, admin gate. */
export function SettingsShell({ children }: { children: React.ReactNode }) {
  const pathname = usePathname();
  const { session } = useSession();
  const isAdmin = session?.role === "admin" || session?.role === "owner";
  // On narrow screens the tab row scrolls; keep the current tab in view.
  const activeRef = useRef<HTMLAnchorElement>(null);
  useEffect(() => activeRef.current?.scrollIntoView({ block: "nearest", inline: "nearest" }), [pathname]);
  return (
    <PageContainer>
      <PageHeader title="Settings" description="Workspace configuration. Changes are recorded in the audit log." />
      <nav aria-label="Settings" className="overflow-x-auto border-b">
        <ul className="flex min-w-max gap-1">
          {TABS.map((t) => {
            const active = pathname === t.href;
            return (
              <li key={t.href}>
                <Link
                  ref={active ? activeRef : undefined}
                  href={t.href}
                  aria-current={active ? "page" : undefined}
                  className={cn(
                    "inline-flex h-9 items-center border-b-2 px-3 text-sm outline-none focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-inset",
                    active ? "border-primary font-medium text-foreground" : "border-transparent text-foreground-secondary hover:text-foreground",
                  )}
                >
                  {t.label}
                </Link>
              </li>
            );
          })}
        </ul>
      </nav>
      {isAdmin ? (
        children
      ) : (
        <EmptyState title="Settings need the admin role" icon={ShieldAlert}>
          Your role in this workspace is {session?.role}. Ask an admin or the owner to make changes.
        </EmptyState>
      )}
    </PageContainer>
  );
}
