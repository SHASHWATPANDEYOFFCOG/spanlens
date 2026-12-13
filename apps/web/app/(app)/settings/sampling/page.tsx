import type { Metadata } from "next";
import { SettingsShell } from "@/features/settings/settings-shell";
import { SamplingSettings } from "@/features/settings/settings-views";

export const metadata: Metadata = { title: "Sampling" };

export default function SamplingSettingsPage() {
  return (
    <SettingsShell>
      <SamplingSettings />
    </SettingsShell>
  );
}
