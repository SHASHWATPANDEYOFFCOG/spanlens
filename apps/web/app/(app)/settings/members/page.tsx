import type { Metadata } from "next";
import { SettingsShell } from "@/features/settings/settings-shell";
import { MembersSettings } from "@/features/settings/settings-views";

export const metadata: Metadata = { title: "Members" };

export default function MembersSettingsPage() {
  return (
    <SettingsShell>
      <MembersSettings />
    </SettingsShell>
  );
}
