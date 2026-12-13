package chstore

import (
	"context"
	"strings"
	"testing"
	"time"

	"spanlens/internal/otlp"
	"spanlens/internal/presample"
)

func TestValuesMatchColumnCounts(t *testing.T) {
	now := time.Unix(1700000000, 5).UTC()
	span := otlp.SpanRow{TenantID: "t", Timestamp: now, Events: []otlp.SpanEvent{{Time: now, Name: "e"}}}
	cases := []struct {
		name string
		vals []any
		cols []string
	}{
		{"spans", SpanValues(&span), SpanColumns},
		{"logs", LogValues(&otlp.LogRow{}), LogColumns},
		{"entry_spans", EntryValues(&presample.EntrySpan{}), EntryColumns},
		{"edges_raw", EdgeValues(&presample.Edge{}), EdgeColumns},
	}
	for _, c := range cases {
		if len(c.vals) != len(c.cols) {
			t.Errorf("%s: %d values for %d columns", c.name, len(c.vals), len(c.cols))
		}
	}
}

func TestSpanValuesFlattenEventsAndNeverPassNilMaps(t *testing.T) {
	now := time.Unix(1700000000, 0).UTC()
	r := otlp.SpanRow{Events: []otlp.SpanEvent{
		{Time: now, Name: "exception", Attributes: map[string]string{"exception.type": "E"}},
		{Time: now.Add(time.Millisecond), Name: "retry"},
	}}
	v := SpanValues(&r)
	idx := func(col string) int {
		for i, c := range SpanColumns {
			if c == col {
				return i
			}
		}
		t.Fatalf("no column %s", col)
		return -1
	}
	if names := v[idx("`events.name`")].([]string); len(names) != 2 || names[1] != "retry" {
		t.Fatalf("names %v", names)
	}
	attrs := v[idx("`events.attributes`")].([]map[string]string)
	if attrs[1] == nil || attrs[0]["exception.type"] != "E" {
		t.Fatalf("attrs %v", attrs)
	}
	if v[idx("span_attributes")].(map[string]string) == nil || v[idx("resource_attributes")].(map[string]string) == nil {
		t.Fatal("nil map would be sent to ClickHouse")
	}
	if ts := v[idx("`events.ts`")].([]time.Time); !ts[1].Equal(now.Add(time.Millisecond)) {
		t.Fatalf("ts %v", ts)
	}
}

func TestInsertStatement(t *testing.T) {
	got := InsertStatement("edges_raw", EdgeColumns)
	if !strings.HasPrefix(got, "INSERT INTO edges_raw (tenant_id, timestamp,") || strings.Contains(got, "VALUES") {
		t.Fatalf("got %q", got)
	}
}

func TestOpenRejectsBadDSNWithoutEchoingIt(t *testing.T) {
	_, err := Open(context.Background(), "clickhouse://u:secret-pass@%zz")
	if err == nil || strings.Contains(err.Error(), "secret-pass") {
		t.Fatalf("err %v", err)
	}
}
