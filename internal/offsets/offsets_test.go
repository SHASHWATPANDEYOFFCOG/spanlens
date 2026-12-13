package offsets

import "testing"

func TestCommitsOnlyContiguousDoneRecords(t *testing.T) {
	tr := New()
	r0 := tr.Track("spans.v1", 0, 10, 2)
	r1 := tr.Track("spans.v1", 0, 11, 2)
	r2 := tr.Track("spans.v1", 0, 12, 2)
	other := tr.Track("logs.v1", 1, 5, 0)

	if c := tr.Committable(); c != nil {
		t.Fatalf("nothing is done yet: %v", c)
	}
	r1.Hold() // e.g. the writer buffered rows from offset 11
	r1.Release()
	r2.Release() // offset 12 is fully done, but 10 and 11 are not
	if c := tr.Committable(); c != nil {
		t.Fatalf("gap at offset 10 must block commits: %v", c)
	}
	r0.Release()
	// Offset 10 is done; 11 is still held by the writer, so the safe commit is 11.
	if c := tr.Committable(); c["spans.v1"][0].Offset != 11 {
		t.Fatalf("commit = %v, want next offset 11", c)
	}
	r1.Release()
	c := tr.Committable()
	if got := c["spans.v1"][0]; got.Offset != 13 || got.Epoch != 2 {
		t.Fatalf("commit = %+v, want next offset 13", got)
	}
	if _, ok := c["logs.v1"]; ok {
		t.Fatal("logs partition committed while its record is pending")
	}
	if tr.Pending() != 1 {
		t.Fatalf("pending %d", tr.Pending())
	}
	if c := tr.Committable(); c != nil {
		t.Fatalf("unchanged offsets reported again: %v", c)
	}
	other.Release()
	if c := tr.Committable(); c["logs.v1"][1].Offset != 6 {
		t.Fatalf("logs commit %v", c)
	}
	tr.Forget("logs.v1", 1)
	if tr.Pending() != 0 {
		t.Fatal("forget kept state")
	}
}

func TestOverReleasePanics(t *testing.T) {
	r := New().Track("t", 0, 0, 0)
	r.Release()
	defer func() {
		if recover() == nil {
			t.Fatal("no panic")
		}
	}()
	r.Release()
}
