import { redirect } from "next/navigation";

// Services is the health overview and the start of the investigation loop.
// The app shell sends visitors without a session to /login; the Services
// empty state links to onboarding when no data has arrived yet.
export default function Home() {
  redirect("/services");
}
