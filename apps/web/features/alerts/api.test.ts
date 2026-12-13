import { describe, expect, it } from "vitest";
import { describeRule, formatSeconds, formatValue, type RuleSpec } from "./api";

const base: RuleSpec = {
  name: "checkout latency",
  kind: "p95_latency",
  service: "checkout",
  span_name: "",
  log_query: "",
  comparator: "gt",
  threshold: 800,
  window_s: 300,
  for_s: 300,
  severity: "warning",
  webhook_url: "",
  enabled: true,
};

describe("alert formatting", () => {
  it("formats windows in the largest whole unit", () => {
    expect(formatSeconds(0)).toBe("0s");
    expect(formatSeconds(45)).toBe("45s");
    expect(formatSeconds(300)).toBe("5m");
    expect(formatSeconds(7200)).toBe("2h");
    expect(formatSeconds(90)).toBe("90s");
  });

  it("formats values in the rule's unit", () => {
    expect(formatValue("error_rate", 0.05)).toBe("5%");
    expect(formatValue("p95_latency", 800)).toBe("800ms");
    expect(formatValue("log_match_count", 1)).toBe("1 line");
    expect(formatValue("log_match_count", 12)).toBe("12 lines");
  });

  it("describes span and log rules in one line", () => {
    expect(describeRule(base)).toBe("p95 latency of checkout > 800ms over 5m, for 5m");
    expect(describeRule({ ...base, kind: "error_rate", threshold: 0.02, comparator: "gte", for_s: 0, span_name: "POST /pay" })).toBe(
      "Error rate of checkout POST /pay ≥ 2% over 5m",
    );
    expect(describeRule({ ...base, kind: "log_match_count", service: "", log_query: "timeout", threshold: 10, window_s: 60 })).toBe(
      'Log lines matching "timeout" > 10 lines over 1m, for 5m',
    );
  });
});
