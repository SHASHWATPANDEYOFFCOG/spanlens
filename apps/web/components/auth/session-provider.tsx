"use client";

import { createContext, useContext, useEffect, useState } from "react";
import { onSessionChange, refreshSession, type Session } from "@/lib/api";

type SessionState =
  | { status: "loading"; session: null }
  | { status: "authenticated"; session: Session }
  | { status: "anonymous"; session: null; error?: string };

const SessionContext = createContext<SessionState>({ status: "loading", session: null });

/** Restores the session from the refresh cookie on load and tracks changes. */
export function SessionProvider({ children }: { children: React.ReactNode }) {
  const [state, setState] = useState<SessionState>({ status: "loading", session: null });

  useEffect(() => {
    const unsubscribe = onSessionChange((s) =>
      setState(s ? { status: "authenticated", session: s } : { status: "anonymous", session: null }),
    );
    refreshSession().catch((err: unknown) =>
      setState({ status: "anonymous", session: null, error: err instanceof Error ? err.message : String(err) }),
    );
    return unsubscribe;
  }, []);

  return <SessionContext value={state}>{children}</SessionContext>;
}

export function useSession(): SessionState {
  return useContext(SessionContext);
}
