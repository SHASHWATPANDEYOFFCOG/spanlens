import { Suspense } from "react";
import { AppShell } from "@/components/app-shell";
import { LoadingState } from "@/components/states";

// The shell reads the URL (time range) and the session, both only known in
// the browser, so it renders inside a Suspense boundary.
export default function AppLayout({ children }: { children: React.ReactNode }) {
  return (
    <Suspense fallback={<LoadingState label="Loading" minHeight={400} />}>
      <AppShell>{children}</AppShell>
    </Suspense>
  );
}
