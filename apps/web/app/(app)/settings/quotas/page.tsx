import type { Metadata } from "next";
import { SettingsShell } from "@/features/settings/settings-shell";
import { QuotaSettings } from "@/features/settings/settings-views";

export const metadata: Metadata = { title: "Quotas" };

export default function QuotaSettingsPage() {
  return (
    <SettingsShell>
      <QuotaSettings />
    </SettingsShell>
  );
}
