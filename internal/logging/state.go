// Copyright Contributors to the kubeadp project

package logging

import (
	"sync"
	"time"

	"github.com/go-logr/logr"
)

// A lasting state (a held update, a queue that accepts no new jobs, an
// unreachable worker) is logged once when it begins and once when it ends, so
// a condition that persists across many reconciles produces two lines instead
// of one per reconcile. State reports the activity of a state by key: the
// first true report writes the begin line (with what turns the state off),
// the report that turns the state false writes the end line (with its
// duration), and reports that change nothing are silent. The map is bounded
// like the repetition control.

// maxStateEntries bounds the size of the state map. A variable so tests can
// shrink it.
var maxStateEntries = 10000

// stateEntry is the progress of one lasting state.
type stateEntry struct {
	began    time.Time // when the state began
	lastSeen time.Time // most recent report of the state
	logger   logr.Logger
	beginMsg string
	endMsg   string
	kv       []any
}

var (
	stateMu  sync.Mutex
	states   = map[string]*stateEntry{}
	stateNow = time.Now
)

// State reports the activity of a lasting state identified by key. active=true
// begins or keeps the state and writes the begin line once; active=false ends
// it and writes the end line once, with the duration. beginMsg names the
// condition at its start, endMsg at its end; endsWith (when non-empty) is
// attached to the begin line as the condition that turns the state off. The
// key must identify the object and the state, never a timestamp.
func State(logger logr.Logger, key string, active bool, beginMsg, endMsg, endsWith string, fields ...Field) {
	now := stateNow()

	stateMu.Lock()
	// Drop entries whose reports stopped long ago: the state ended unobserved.
	for k, e := range states {
		if now.Sub(e.lastSeen) > rateDropAfter {
			delete(states, k)
		}
	}
	stateCap()

	prev, existed := states[key]
	if active {
		if existed {
			prev.lastSeen = now
			stateMu.Unlock()
			return
		}
		kv := flatten(fields)
		beginKV := append([]any{}, kv...)
		beginKV = append(beginKV, "state", "begun")
		if endsWith != "" {
			beginKV = append(beginKV, "endsWhen", endsWith)
		}
		states[key] = &stateEntry{began: now, lastSeen: now, logger: logger,
			beginMsg: beginMsg, endMsg: endMsg, kv: kv}
		stateMu.Unlock()
		emit(logger, LevelInfo, beginMsg, nil, beginKV)
		return
	}

	if !existed {
		stateMu.Unlock()
		return
	}
	delete(states, key)
	// The closing call may name what actually happened; otherwise the begin
	// line's endMsg names it.
	if endMsg == "" {
		endMsg = prev.endMsg
	}
	endKV := append([]any{}, prev.kv...)
	endKV = append(endKV, "state", "ended", "duration", now.Sub(prev.began).String())
	stateMu.Unlock()
	emit(prev.logger, LevelInfo, endMsg, nil, endKV)
}

// debugVal is one remembered debug outcome: its value and when it was last
// seen, so a silent key ages out like a repetition-control entry.
type debugVal struct {
	value    string
	lastSeen time.Time
}

var debugVals = map[string]*debugVal{}

// DebugChanged writes a debug line only when the reported value of key
// changed since the last report of that key, so a repeated debug line of an
// unchanged outcome is not written again for the same object. The key must
// identify the object and the outcome, never a timestamp. The map is bounded
// like the repetition control.
func DebugChanged(logger logr.Logger, key, msg, value string, fields ...Field) {
	now := stateNow()

	stateMu.Lock()
	// Drop values whose reports stopped long ago: the outcome is stale.
	for k, d := range debugVals {
		if now.Sub(d.lastSeen) > rateDropAfter {
			delete(debugVals, k)
		}
	}
	if len(debugVals) >= maxStateEntries {
		var staleKey string
		var staleTime time.Time
		for k, d := range debugVals {
			if staleKey == "" || d.lastSeen.Before(staleTime) {
				staleKey, staleTime = k, d.lastSeen
			}
		}
		if staleKey != "" {
			delete(debugVals, staleKey)
		}
	}
	d, existed := debugVals[key]
	if existed && d.value == value {
		stateMu.Unlock()
		return
	}
	debugVals[key] = &debugVal{value: value, lastSeen: now}
	stateMu.Unlock()
	emit(logger, LevelDebug, msg, nil, flatten(fields))
}

// stateCap bounds the size of the state map, dropping the stalest entry when
// full. Called with the lock held.
func stateCap() {
	if len(states) < maxStateEntries {
		return
	}
	var staleKey string
	var staleTime time.Time
	for k, e := range states {
		if staleKey == "" || e.lastSeen.Before(staleTime) {
			staleKey, staleTime = k, e.lastSeen
		}
	}
	if staleKey != "" {
		delete(states, staleKey)
	}
}

// LogPhaseChange writes one info line only when a stored phase changed, by
// comparing the phase read from storage (from) with the phase just written
// (to). It is stateless: it is called at the point a status has been stored
// successfully, so a line only ever reports a transition that actually
// happened, exactly once, and never a change that a conflict rolled back. 'to'
// is reported as the phase field and 'from' is always present; the reason is
// the condition reason for the new phase, named by the caller. There is no
// remembered state, so a restart can never invent a transition.
func LogPhaseChange(logger logr.Logger, from, to, reason string, fields ...Field) {
	if from == to {
		return
	}
	kv := flatten(fields)
	kv = append(kv, "from", from, "phase", to, "reason", reason)
	emit(logger, LevelInfo, "phase changed", nil, kv)
}
