"""Checks the demo Collector's span file and prints a summary.

    python demo/collector/check_traces.py demo/collector/out/traces.jsonl
    python demo/collector/check_traces.py --count-spans <file>   # prints only the number of spans

Passes (exit 0) when every demo service exported spans and at least one
trace crosses all three services, which proves W3C trace context propagates
Node -> Go -> Python. Uses only the standard library.
"""

import collections
import json
import sys

SERVICES = {"frontend-api", "checkout", "inventory"}


def load(path):
    spans = []
    with open(path, encoding="utf-8") as f:
        for line in f:
            line = line.strip()
            if not line:
                continue
            for rs in json.loads(line).get("resourceSpans", []):
                attrs = rs.get("resource", {}).get("attributes", [])
                svc = next((a["value"].get("stringValue") for a in attrs if a["key"] == "service.name"), "?")
                for ss in rs.get("scopeSpans", []):
                    spans.extend((svc, s) for s in ss.get("spans", []))
    return spans


def main(path):
    spans = load(path)
    per_service = collections.Counter(svc for svc, _ in spans)
    traces = collections.defaultdict(set)
    for svc, s in spans:
        traces[s["traceId"]].add(svc)
    crossing = sum(1 for v in traces.values() if SERVICES <= v)
    errors = collections.Counter((svc, s["name"]) for svc, s in spans if s.get("status", {}).get("code") == 2)
    names = collections.Counter((svc, s["name"]) for svc, s in spans)

    print(f"spans: {len(spans)} {dict(per_service)}")
    print(f"traces: {len(traces)}, crossing all three services: {crossing}")
    print(f"error spans: {dict(errors)}")
    for (svc, name), n in sorted(names.items()):
        print(f"  {svc:<13} {name:<28} {n}")
    slow = [(int(s["endTimeUnixNano"]) - int(s["startTimeUnixNano"])) / 1e6 for _, s in spans if s["name"] == "inventory.slow_path"]
    if slow:
        print(f"inventory.slow_path ms: min {min(slow):.1f} max {max(slow):.1f}")

    missing = SERVICES - set(per_service)
    if missing:
        print(f"FAIL: no spans from {sorted(missing)}")
        return 1
    if crossing == 0:
        print("FAIL: no trace crosses all three services (context propagation broken)")
        return 1
    print("PASS")
    return 0


if __name__ == "__main__":
    args = sys.argv[1:]
    if args and args[0] == "--count-spans":
        # Used by CI to compare what the shop sent with what ClickHouse stored.
        print(len(load(args[1] if len(args) > 1 else "demo/collector/out/traces.jsonl")))
        sys.exit(0)
    sys.exit(main(args[0] if args else "demo/collector/out/traces.jsonl"))
