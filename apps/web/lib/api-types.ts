/**
 * Response types for the query API. They mirror docs/api/openapi.yaml and the
 * JSON tags in internal/chstore/queries.go and internal/traces/traces.go;
 * change all three together.
 */

export type SpanKind = "unspecified" | "internal" | "server" | "client" | "producer" | "consumer";
export type StatusCode = "unset" | "ok" | "error";
export type Attributes = Record<string, string>;

export interface TraceSummary {
  trace_id: string;
  root_service: string;
  root_operation: string;
  start: string;
  duration_ms: number;
  span_count: number;
  error: boolean;
  services: string[];
  sample_weight: number;
}

export interface TraceSearchResponse {
  traces: TraceSummary[];
  next_cursor?: string;
}

export interface SpanEvent {
  time: string;
  name: string;
  attributes: Attributes | null;
}

export interface Span {
  span_id: string;
  parent_span_id?: string;
  service_name: string;
  span_name: string;
  span_kind: SpanKind;
  status_code: StatusCode;
  status_message?: string;
  start: string;
  duration_ms: number;
  offset_ms: number;
  depth: number;
  orphan?: boolean;
  skew_adjusted_ms?: number;
  self_time_ms?: number;
  on_critical_path?: boolean;
  resource_attributes: Attributes | null;
  attributes: Attributes | null;
  events: SpanEvent[] | null;
}

export interface Trace {
  trace_id: string;
  start: string;
  duration_ms: number;
  services: string[] | null;
  error: boolean;
  sample_weight: number;
  spans: Span[];
  critical_path: string[] | null;
  warnings: string[] | null;
  truncated?: boolean;
}

export interface LogRecord {
  timestamp: string;
  trace_id?: string;
  span_id?: string;
  severity_text: string;
  severity_number: number;
  service_name: string;
  body: string;
  resource_attributes: Attributes | null;
  attributes: Attributes | null;
}

export interface LogSearchResponse {
  logs: LogRecord[];
  next_cursor?: string;
}

export interface TraceLogsResponse {
  logs: LogRecord[];
  truncated: boolean;
}

export interface HistogramBucket {
  time: string;
  counts: Record<string, number>;
}

export interface LogHistogram {
  step_seconds: number;
  buckets: HistogramBucket[] | null;
}

export interface ServiceSummary {
  service_name: string;
  calls: number;
  errors: number;
  error_rate: number;
  rate_per_sec: number;
  p50_ms: number;
  p95_ms: number;
  p99_ms: number;
}

export interface Operation {
  span_name: string;
  calls: number;
  errors: number;
  error_rate: number;
  rate_per_sec: number;
  p50_ms: number;
  p95_ms: number;
  p99_ms: number;
}

export interface REDPoint {
  time: string;
  rate_per_sec: number;
  error_rate: number;
  p50_ms: number;
  p95_ms: number;
  p99_ms: number;
  calls: number;
}

export interface REDSeries {
  step_seconds: number;
  points: REDPoint[] | null;
}

export interface MapNode {
  service_name: string;
  calls: number;
  error_rate: number;
  p95_ms: number;
}

export interface MapEdge {
  parent_service: string;
  child_service: string;
  calls: number;
  errors: number;
  error_rate: number;
  p95_ms: number;
}

export interface ServiceMap {
  nodes: MapNode[] | null;
  edges: MapEdge[] | null;
}

export interface OnboardingStatus {
  received: boolean;
  last_span_at?: string;
  spans_last_hour: number;
  services: string[] | null;
}
