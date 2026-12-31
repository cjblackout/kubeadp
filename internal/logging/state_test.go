// Copyright Contributors to the kubeadp project

package logging

import (
	"testing"
)

// resetState clears the state and debug maps so each test starts clean.
func resetState() {
	stateMu.Lock()
	defer stateMu.Unlock()
	states = map[string]*stateEntry{}
	debugVals = map[string]*debugVal{}
}

func TestStateBeginsOnceEndsOnce(t *testing.T) {
	resetState()
	sink, logger := testLogger()

	// A lasting state is logged once when it begins.
	State(logger, "hold:ns/a", true, "holding update", "apply held update", "jobs finished", Int("runningJobs", 2))
	// Further reports while the state lasts are silent.
	State(logger, "hold:ns/a", true, "", "", "")
	State(logger, "hold:ns/a", true, "", "", "")

	lines := sink.lines()
	if len(lines) != 1 {
		t.Fatalf("want exactly 1 begin line, got %d", len(lines))
	}
	if lines[0].level != 0 {
		t.Errorf("begin line level = %d, want info (0)", lines[0].level)
	}
	if got := findKV(t, lines[0].kv, "state"); got != "begun" {
		t.Errorf("begin state field = %v, want begun", got)
	}
	if got := findKV(t, lines[0].kv, "endsWhen"); got != "jobs finished" {
		t.Errorf("endsWhen field = %v, want the ending condition", got)
	}
	if got := findKV(t, lines[0].kv, "runningJobs"); got != 2 {
		t.Errorf("runningJobs field = %v, want 2", got)
	}

	// Ending the state writes one line with the duration; ending it again is
	// silent because the state is no longer active.
	State(logger, "hold:ns/a", false, "", "", "")
	State(logger, "hold:ns/a", false, "", "", "")

	lines = sink.lines()
	if len(lines) != 2 {
		t.Fatalf("want exactly 2 lines (begin + end), got %d", len(lines))
	}
	if got := findKV(t, lines[1].kv, "state"); got != "ended" {
		t.Errorf("end state field = %v, want ended", got)
	}
	if got := findKV(t, lines[1].kv, "duration"); got == nil || got == "" {
		t.Errorf("end line missing duration field, got %v", got)
	}
	if lines[1].msg != "apply held update" {
		t.Errorf("end message = %q, want the end message", lines[1].msg)
	}
}

func TestStateNotActiveIsSilent(t *testing.T) {
	resetState()
	sink, logger := testLogger()

	// Reporting a state as inactive when it was never active is silent.
	State(logger, "hold:ns/b", false, "", "", "")
	if n := len(sink.lines()); n != 0 {
		t.Fatalf("want no lines, got %d", n)
	}
}

// TestStateEndMessageOverride verifies a closing call can name what actually
// happened: a hold that ends without applying anything (the change was taken
// back) must not reuse the begin line's end message.
func TestStateEndMessageOverride(t *testing.T) {
	resetState()
	sink, logger := testLogger()

	State(logger, "hold:ns/d", true, "holding update", "Applying held update", "jobs finished")
	// The state ends but nothing was applied: the closing call overrides the
	// begin-captured message.
	State(logger, "hold:ns/d", false, "", "Held update no longer needed", "")

	lines := sink.lines()
	if len(lines) != 2 {
		t.Fatalf("want exactly 2 lines, got %d", len(lines))
	}
	if lines[1].msg != "Held update no longer needed" {
		t.Errorf("end message = %q, want the closing override", lines[1].msg)
	}
}

func TestDebugChangedWritesOnlyOnChange(t *testing.T) {
	resetState()
	sink, logger := testLogger()

	DebugChanged(logger, "job:n1/one", "evaluated job state", "Running/Running")
	DebugChanged(logger, "job:n1/one", "evaluated job state", "Running/Running")
	DebugChanged(logger, "job:n1/one", "evaluated job state", "Completed/Completed")

	lines := sink.lines()
	if len(lines) != 2 {
		t.Fatalf("want 2 lines (first and changed), got %d", len(lines))
	}
	for i, l := range lines {
		if l.level != 1 {
			t.Errorf("line %d level = %d, want debug (V(1))", i, l.level)
		}
	}
	if lines[0].msg != lines[1].msg {
		t.Errorf("messages differ: %q vs %q", lines[0].msg, lines[1].msg)
	}
}

// TestUnchangedStateNoInfoLine reconciles a state that does not change 50
// times and requires no second line: an unchanged Agent or Job must not flood
// the info stream.
func TestUnchangedStateNoInfoLine(t *testing.T) {
	resetState()
	sink, logger := testLogger()

	for i := 0; i < 50; i++ {
		State(logger, "hold:ns/c", true, "holding update", "apply held update", "jobs finished")
		DebugChanged(logger, "job:n1/c", "evaluated job state", "Queued/Queued")
	}

	lines := sink.lines()
	if len(lines) != 2 {
		t.Fatalf("50 unchanged reconciles: want 2 info/debug lines total, got %d", len(lines))
	}
}

// TestLogPhaseChangeWritesOnlyOnChange verifies the stateless lifecycle line:
// a phase that did not change writes nothing, and a real transition writes
// exactly one line with from (always present), the new phase and the reason.
func TestLogPhaseChangeWritesOnlyOnChange(t *testing.T) {
	sink, logger := testLogger()

	// No transition: the stored phase and the written phase are identical.
	LogPhaseChange(logger, "Running", "Running", "admit", Object("Job", "ns1", "j1"))
	// A real transition Pending -> Running: the stored phase was Pending.
	LogPhaseChange(logger, "Pending", "Running", "admit", Object("Job", "ns1", "j1"))
	// Next reconcile: the stored phase is now Running and it did not change,
	// so nothing is written.
	LogPhaseChange(logger, "Running", "Running", "admit", Object("Job", "ns1", "j1"))
	// Back to Pending is a second transition.
	LogPhaseChange(logger, "Running", "Pending", "capacity", Object("Job", "ns1", "j1"))

	lines := sink.lines()
	if len(lines) != 2 {
		t.Fatalf("want 2 transition lines, got %d", len(lines))
	}
	for i, l := range lines {
		if l.level != 0 {
			t.Errorf("line %d level = %d, want info (0)", i, l.level)
		}
	}
	if got := findKV(t, lines[0].kv, "from"); got != "Pending" {
		t.Errorf("line 0 from = %v, want Pending", got)
	}
	if got := findKV(t, lines[0].kv, "phase"); got != "Running" {
		t.Errorf("line 0 phase = %v, want Running", got)
	}
	if got := findKV(t, lines[0].kv, "reason"); got != "admit" {
		t.Errorf("line 0 reason = %v, want admit", got)
	}
	if got := findKV(t, lines[1].kv, "from"); got != "Running" {
		t.Errorf("line 1 from = %v, want Running", got)
	}
}
