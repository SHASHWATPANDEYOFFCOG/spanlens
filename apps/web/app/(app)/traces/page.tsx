import type { Metadata } from "next";
import { TraceSearchView } from "@/features/traces/search-view";

export const metadata: Metadata = { title: "Traces" };

export default function TracesPage() {
  return <TraceSearchView />;
}
