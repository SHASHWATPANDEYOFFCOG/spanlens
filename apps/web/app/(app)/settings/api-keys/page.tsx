import type { Metadata } from "next";
import { ApiKeys } from "@/components/api-keys/api-keys";
import { SettingsShell } from "@/features/settings/settings-shell";

export const metadata: Metadata = { title: "API keys" };

export default function ApiKeysPage() {
  return (
    <SettingsShell>
      <ApiKeys />
    </SettingsShell>
  );
}
