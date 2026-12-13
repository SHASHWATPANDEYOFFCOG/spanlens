/** Builds a query string, skipping empty values. Arrays repeat the key. */
export function qs(params: Record<string, string | number | undefined | null | (string | number)[]>): string {
  const out = new URLSearchParams();
  for (const [k, v] of Object.entries(params)) {
    if (v === undefined || v === null || v === "") continue;
    if (Array.isArray(v)) v.forEach((x) => out.append(k, String(x)));
    else out.set(k, String(v));
  }
  const s = out.toString();
  return s ? `?${s}` : "";
}
