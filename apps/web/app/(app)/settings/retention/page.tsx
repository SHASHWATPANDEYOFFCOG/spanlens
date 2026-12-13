import type { Metadata } from "next";
import { SettingsShell } from "@/features/settings/settings-shell";
import { RetentionSettings } from "@/features/settings/settings-views";

export const metadata: Metadata = { title: "Retention" };

export default function RetentionSettingsPage() {
  return (
    <SettingsShell>
      <RetentionSettings />
    </SettingsShell>
  );
}
