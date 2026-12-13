import { redirect } from "next/navigation";

// API key management is the only signed-in page in week 1. The app shell
// sends visitors without a session to /login.
export default function Home() {
  redirect("/settings/api-keys");
}
