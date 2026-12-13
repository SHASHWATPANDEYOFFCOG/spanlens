import type { Metadata } from "next";
import { ServiceMapView } from "@/features/map/service-map";

export const metadata: Metadata = { title: "Service map" };

export default function MapPage() {
  return <ServiceMapView />;
}
