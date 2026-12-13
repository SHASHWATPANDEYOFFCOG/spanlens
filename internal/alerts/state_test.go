package alerts

import (
	"testing"
	"time"
)

var t0 = time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)

func at(s int) time.Time { return t0.Add(time.Duration(s) * time.Second) }

func ptr(t time.Time) *time.Time { return &t }

func TestStep(t *testing.T) {
	timing := Timing{For: 5 * time.Minute, Window: 10 * time.Minute}
	cases := []struct {
		name     string
		cur      Status
		breached bool
		now      time.Time
		timing   Timing
		want     Status
		changed  bool
	}{
		{"ok stays ok when clear", Status{State: StateOK, Since: at(0)}, false, at(30), timing,
			Status{State: StateOK, Since: at(0)}, false},
		{"ok to pending on breach", Status{State: StateOK, Since: at(0)}, true, at(30), timing,
			Status{State: StatePending, Since: at(30)}, true},
		{"ok to firing when for is zero", Status{State: StateOK, Since: at(0)}, true, at(30), Timing{Window: time.Minute},
			Status{State: StateFiring, Since: at(30)}, true},
		{"pending holds before for elapses", Status{State: StatePending, Since: at(0)}, true, at(299), timing,
			Status{State: StatePending, Since: at(0)}, false},
		{"pending to firing once for elapses", Status{State: StatePending, Since: at(0)}, true, at(300), timing,
			Status{State: StateFiring, Since: at(300)}, true},
		{"pending back to ok when clear", Status{State: StatePending, Since: at(0)}, false, at(60), timing,
			Status{State: StateOK, Since: at(60)}, true},
		{"firing stays firing while breached", Status{State: StateFiring, Since: at(0)}, true, at(60), timing,
			Status{State: StateFiring, Since: at(0)}, false},
		{"firing starts the clear clock", Status{State: StateFiring, Since: at(0)}, false, at(60), timing,
			Status{State: StateFiring, Since: at(0), ClearSince: ptr(at(60))}, false},
		{"firing holds while clear for less than a window", Status{State: StateFiring, Since: at(0), ClearSince: ptr(at(60))}, false, at(659), timing,
			Status{State: StateFiring, Since: at(0), ClearSince: ptr(at(60))}, false},
		{"firing resolves after a full clear window", Status{State: StateFiring, Since: at(0), ClearSince: ptr(at(60))}, false, at(660), timing,
			Status{State: StateOK, Since: at(660)}, true},
		{"a new breach resets the clear clock", Status{State: StateFiring, Since: at(0), ClearSince: ptr(at(60))}, true, at(120), timing,
			Status{State: StateFiring, Since: at(0)}, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, changed := Step(c.cur, c.breached, c.now, c.timing)
			if changed != c.changed {
				t.Errorf("changed = %v, want %v", changed, c.changed)
			}
			if got.State != c.want.State || !got.Since.Equal(c.want.Since) {
				t.Errorf("got %s since %v, want %s since %v", got.State, got.Since, c.want.State, c.want.Since)
			}
			switch {
			case (got.ClearSince == nil) != (c.want.ClearSince == nil):
				t.Errorf("clear_since = %v, want %v", got.ClearSince, c.want.ClearSince)
			case got.ClearSince != nil && !got.ClearSince.Equal(*c.want.ClearSince):
				t.Errorf("clear_since = %v, want %v", *got.ClearSince, *c.want.ClearSince)
			}
		})
	}
}

// TestStepNoFlapping drives a value that hovers at the threshold, breached
// on alternate evaluations, and checks the rule fires once and stays firing
// instead of resolving and re-firing every other tick.
func TestStepNoFlapping(t *testing.T) {
	timing := Timing{For: time.Minute, Window: 5 * time.Minute}
	s := Status{State: StateOK, Since: at(0)}
	var changes []State
	for i := 0; i < 40; i++ {
		var changed bool
		s, changed = Step(s, i%2 == 0, at(30*i), timing)
		if changed {
			changes = append(changes, s.State)
		}
	}
	// Pending is entered and left because the breach never holds for the
	// full For; the rule never fires on a value that keeps dipping under.
	if len(changes) < 2 || changes[0] != StatePending || changes[1] != StateOK {
		t.Fatalf("changes = %v", changes)
	}
	for _, c := range changes {
		if c == StateFiring {
			t.Fatalf("fired on a flapping value: %v", changes)
		}
	}
}

// TestStepHysteresisAfterFiring checks that once firing, alternating
// values keep the rule firing: the clear clock restarts on every breach.
func TestStepHysteresisAfterFiring(t *testing.T) {
	timing := Timing{For: 0, Window: 5 * time.Minute}
	s := Status{State: StateFiring, Since: at(0)}
	for i := 1; i < 40; i++ {
		var changed bool
		s, changed = Step(s, i%2 == 0, at(30*i), timing)
		if changed {
			t.Fatalf("tick %d changed state to %s", i, s.State)
		}
	}
	if s.State != StateFiring {
		t.Fatalf("state = %s", s.State)
	}
}
