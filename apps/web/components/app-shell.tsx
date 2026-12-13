"use client";

import { Activity, BellRing, LogOut, Menu, Network, Rocket, ScrollText, Settings, Waypoints, X } from "lucide-react";
import Link from "next/link";
import { usePathname, useRouter, useSearchParams } from "next/navigation";
import { Dialog } from "radix-ui";
import { useEffect, useState } from "react";
import { useSession } from "@/components/auth/session-provider";
import { LoadingState } from "@/components/states";
import { ThemeToggle } from "@/components/theme-toggle";
import { TimeRangePicker, TimeRangeProvider } from "@/components/time-range";
import { Button } from "@/components/ui/button";
import { logout } from "@/lib/api";
import { rangeQuery } from "@/lib/time-range";
import { cn } from "@/lib/utils";

interface NavItem {
  href: string;
  label: string;
  icon: React.ComponentType<{ className?: string; "aria-hidden"?: boolean }>;
  /** Whether the page uses the global time range (carried across links, picker shown). */
  ranged: boolean;
  /** Path prefix that marks the item active, when it differs from href. */
  match?: string;
}

const investigate: NavItem[] = [
  { href: "/services", label: "Services", icon: Activity, ranged: true },
  { href: "/traces", label: "Traces", icon: Waypoints, ranged: true },
  { href: "/logs", label: "Logs", icon: ScrollText, ranged: true },
  { href: "/map", label: "Service map", icon: Network, ranged: true },
  { href: "/alerts", label: "Alerts", icon: BellRing, ranged: true },
];
const setup: NavItem[] = [
  { href: "/onboarding", label: "Send data", icon: Rocket, ranged: false },
  { href: "/settings/api-keys", label: "Settings", icon: Settings, ranged: false, match: "/settings" },
];

function isActive(pathname: string, href: string) {
  return pathname === href || pathname.startsWith(`${href}/`);
}

function NavList({ onNavigate }: { onNavigate?: () => void }) {
  const pathname = usePathname();
  const params = useSearchParams();
  const carry = rangeQuery(params);
  const group = (title: string, items: NavItem[]) => (
    <div className="flex flex-col gap-0.5">
      <p className="px-2 pb-1 text-xs font-medium text-muted-foreground">{title}</p>
      {items.map((item) => {
        const active = isActive(pathname, item.match ?? item.href);
        return (
          <Link
            key={item.href}
            href={item.ranged ? `${item.href}${carry}` : item.href}
            onClick={onNavigate}
            aria-current={active ? "page" : undefined}
            className={cn(
              "flex h-8 items-center gap-2 rounded-md px-2 text-sm transition-colors",
              active ? "bg-accent font-medium text-accent-foreground" : "text-foreground-secondary hover:bg-accent/60 hover:text-foreground",
            )}
          >
            <item.icon aria-hidden className="size-4 shrink-0" />
            {item.label}
          </Link>
        );
      })}
    </div>
  );
  return (
    <nav aria-label="Main" className="flex flex-col gap-5">
      {group("Investigate", investigate)}
      {group("Setup", setup)}
    </nav>
  );
}

/** Signed-in layout: sidebar navigation, top bar with time range, session guard. */
export function AppShell({ children }: { children: React.ReactNode }) {
  const state = useSession();
  const router = useRouter();
  const pathname = usePathname();
  const [menuOpen, setMenuOpen] = useState(false);

  useEffect(() => {
    if (state.status === "anonymous") router.replace("/login");
  }, [state.status, router]);

  if (state.status !== "authenticated") return <LoadingState label="Checking your session" minHeight={400} />;
  const { session } = state;
  const ranged = investigate.some((i) => isActive(pathname, i.href));

  async function onLogout() {
    try {
      await logout();
    } finally {
      router.replace("/login");
    }
  }

  const brand = (
    <Link href="/services" className="flex h-header items-center gap-2 px-4 font-semibold tracking-tight">
      <Waypoints aria-hidden className="size-4 text-primary" />
      Spanlens
    </Link>
  );

  return (
    <TimeRangeProvider>
      <a href="#main" className="sr-only z-(--z-toast) rounded-md bg-primary px-3 py-2 text-primary-foreground focus:not-sr-only focus:fixed focus:top-2 focus:left-2">
        Skip to content
      </a>
      <div className="flex min-h-dvh">
        <aside className="sticky top-0 hidden h-dvh w-sidebar shrink-0 flex-col border-r bg-surface lg:flex">
          {brand}
          <div className="flex-1 overflow-y-auto px-2 py-3">
            <NavList />
          </div>
          <div className="border-t px-4 py-3 text-xs text-muted-foreground">
            <p className="truncate font-medium text-foreground-secondary" title={`Workspace slug: ${session.tenant.slug}`}>
              {session.tenant.name}
            </p>
            <p className="truncate" title={session.user.email}>
              {session.user.email} · {session.role}
            </p>
          </div>
        </aside>

        <div className="flex min-w-0 flex-1 flex-col">
          <header className="sticky top-0 z-(--z-sticky) flex h-header shrink-0 items-center gap-2 border-b bg-background/95 px-2 backdrop-blur-sm md:px-4">
            <Dialog.Root open={menuOpen} onOpenChange={setMenuOpen}>
              <Dialog.Trigger asChild>
                <Button variant="ghost" size="icon-sm" className="lg:hidden" aria-label="Open navigation">
                  <Menu aria-hidden />
                </Button>
              </Dialog.Trigger>
              <Dialog.Portal>
                <Dialog.Overlay className="fixed inset-0 z-(--z-drawer) bg-black/30 data-[state=open]:animate-in data-[state=open]:fade-in-0" />
                <Dialog.Content className="fixed inset-y-0 left-0 z-(--z-drawer) flex w-64 flex-col border-r bg-surface shadow-lg data-[state=open]:animate-in data-[state=open]:slide-in-from-left">
                  <div className="flex items-center justify-between pr-2">
                    <Dialog.Title asChild>{brand}</Dialog.Title>
                    <Dialog.Description className="sr-only">Site navigation</Dialog.Description>
                    <Dialog.Close asChild>
                      <Button variant="ghost" size="icon-sm" aria-label="Close navigation">
                        <X aria-hidden />
                      </Button>
                    </Dialog.Close>
                  </div>
                  <div className="px-2 py-3">
                    <NavList onNavigate={() => setMenuOpen(false)} />
                  </div>
                </Dialog.Content>
              </Dialog.Portal>
            </Dialog.Root>
            <span className="truncate text-sm font-medium lg:hidden">Spanlens</span>
            <div className="ml-auto flex items-center gap-1">
              {ranged && <TimeRangePicker />}
              <ThemeToggle />
              <Button variant="ghost" size="sm" onClick={onLogout}>
                <LogOut aria-hidden />
                <span className="hidden sm:inline">Sign out</span>
              </Button>
            </div>
          </header>
          <main id="main" tabIndex={-1} className="min-w-0 flex-1 outline-none">
            {children}
          </main>
        </div>
      </div>
    </TimeRangeProvider>
  );
}
