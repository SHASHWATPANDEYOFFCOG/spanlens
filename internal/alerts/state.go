package alerts

import "time"

// State is where a rule is in its lifecycle.
type State string

// States.
const (
	StateOK      State = "ok"
	StatePending State = "pending"
	StateFiring  State = "firing"
)

// Status is a rule's persisted state.
type Status struct {
	State State
	// Since is when the rule entered State.
	Since time.Time
	// ClearSince is set while firing and the condition has stopped holding:
	// the time it first evaluated clear. Nil otherwise.
	ClearSince *time.Time
}

// Timing is the part of a rule the state machine needs.
type Timing struct {
	For    time.Duration // breach must hold this long before firing
	Window time.Duration // a firing rule resolves after this long clear
}

// Step applies one evaluation. breached is whether the condition held at
// now; a rule with no data (no traffic in the window) is not breached.
// It returns the new status and whether State changed; a change means an
// alert event and a notification. ClearSince may change without a state
// change.
//
// Transitions:
//
//	ok      --breach-->                    pending (or firing when For is 0)
//	pending --breach held for For-->       firing
//	pending --clear-->                     ok
//	firing  --clear for one full Window--> ok
//
// The firing → ok delay is hysteresis: a value hovering at the threshold
// would otherwise fire and resolve on alternate evaluations.
func Step(cur Status, breached bool, now time.Time, t Timing) (Status, bool) {
	switch cur.State {
	case StatePending:
		if !breached {
			return Status{State: StateOK, Since: now}, true
		}
		if now.Sub(cur.Since) >= t.For {
			return Status{State: StateFiring, Since: now}, true
		}
		return Status{State: StatePending, Since: cur.Since}, false

	case StateFiring:
		if breached {
			return Status{State: StateFiring, Since: cur.Since}, false
		}
		if cur.ClearSince == nil {
			cs := now
			return Status{State: StateFiring, Since: cur.Since, ClearSince: &cs}, false
		}
		if now.Sub(*cur.ClearSince) >= t.Window {
			return Status{State: StateOK, Since: now}, true
		}
		return cur, false

	default: // ok; the database allows no other value
		if !breached {
			return Status{State: StateOK, Since: cur.Since}, false
		}
		if t.For <= 0 {
			return Status{State: StateFiring, Since: now}, true
		}
		return Status{State: StatePending, Since: now}, true
	}
}
