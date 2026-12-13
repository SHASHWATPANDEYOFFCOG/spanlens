package otlp

import (
	"bytes"
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Regenerate after an intended change with:
//
//	go test ./internal/otlp -run TestGolden -update
//
// then review the diff of testdata/golden/*.rows.json like any code change.
var update = flag.Bool("update", false, "rewrite golden row files")

// The .pb files are real OTLP/HTTP request bodies captured from the demo
// shop's SDKs (Go 1.48.0, Python 1.46.1, JavaScript 0.302.0). Resource
// attributes naming the capture machine (host, user, paths) were replaced
// with neutral values; spans and everything else are as the SDKs sent them.
func TestGoldenSDKPayloads(t *testing.T) {
	files, err := filepath.Glob(filepath.Join("testdata", "golden", "*.traces.pb"))
	if err != nil || len(files) == 0 {
		t.Fatalf("no golden payloads: %v", err)
	}
	for _, f := range files {
		name := strings.TrimSuffix(filepath.Base(f), ".traces.pb")
		t.Run(name, func(t *testing.T) {
			body, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			req, err := UnmarshalTraces(body, EncodingProtobuf)
			if err != nil {
				t.Fatal(err)
			}
			split, err := SplitTraces(req.ResourceSpans, DefaultRedactor())
			if err != nil {
				t.Fatal(err)
			}
			if split.Rejected != 0 || split.Accepted == 0 {
				t.Fatalf("accepted %d rejected %d (%v)", split.Accepted, split.Rejected, split.FirstError)
			}
			var rows []SpanRow
			for _, b := range split.Batches {
				data, err := DecodeTraces(b.Value)
				if err != nil {
					t.Fatal(err)
				}
				rs, invalid := SpanRows(data, RowContext{TenantID: "tenant", RetentionDays: 7})
				if invalid != 0 {
					t.Fatalf("%d invalid rows after split", invalid)
				}
				for _, r := range rs {
					if b.Key != r.TraceID {
						t.Fatalf("record key %q holds span of trace %q", b.Key, r.TraceID)
					}
				}
				rows = append(rows, rs...)
			}
			got, err := json.MarshalIndent(rows, "", "  ")
			if err != nil {
				t.Fatal(err)
			}
			got = append(got, '\n')
			golden := filepath.Join("testdata", "golden", name+".rows.json")
			if *update {
				if err := os.WriteFile(golden, got, 0o600); err != nil {
					t.Fatal(err)
				}
				return
			}
			want, err := os.ReadFile(golden)
			if err != nil {
				t.Fatalf("%v (run with -update to create it)", err)
			}
			if !bytes.Equal(bytes.ReplaceAll(want, []byte("\r\n"), []byte("\n")), got) {
				t.Fatalf("rows differ from %s; run with -update and review the diff", golden)
			}
		})
	}
}
