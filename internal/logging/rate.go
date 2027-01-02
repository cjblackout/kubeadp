// Copyright Contributors to the kubeadp project

package logging

import (
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/go-logr/logr"
)

// The repetition control keeps one repeating failure from flooding the log:
// the first line for a key is written at once, further reports count
// silently, at most one line per rateInterval carries the suppressed count,
// and a CHANGED cause logs at once. The end of a failure is written when the
// operation succeeds again (Succeeded); an entry that stops reporting is
// dropped silently after rateDropAfter. Entries are swept lazily on the next
// report, so no background work is needed.

const (
	// rateInterval is the minimum distance between two lines of one failure.
	rateInterval = 10 * time.Minute
	// rateDropAfter without a report drops an entry silently: the failure is
	// over, but nobody observed the end through a success.
	rateDropAfter = time.Hour
	// maxRateCauses is how many different causes one key may track per
	// episode before the oldest cause is forgotten.
	maxRateCauses = 5
)

// maxRateEntries bounds the size of the repetition-control map. It is a
// variable so tests can shrink it.
var maxRateEntries = 10000

// rateCause is one distinct normalized cause of an episode.
type rateCause struct {
	normalized string
	lastSeen   time.Time
}

// rateEntry is the state of one failing operation.
type rateEntry struct {
	first      time.Time // first report of the episode
	lastReport time.Time // most recent report
	lastLogged time.Time // most recent line written
	count      int       // reports suppressed since the last line
	total      int       // reports of the whole episode
	causes     []rateCause

	logger logr.Logger
	level  Level
	msg    string
	cause  string
	kv     []any
}

var (
	rateMu  sync.Mutex
	rates   = map[string]*rateEntry{}
	rateNow = time.Now
)

// uidPattern matches the object uids of Kubernetes error messages.
var uidPattern = regexp.MustCompile(`[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}`)

// hexPattern matches long hexadecimal runs (resource versions of some kinds,
// etcd revision ids, commit hashes).
var hexPattern = regexp.MustCompile(`\b[0-9a-fA-F]{12,}\b`)

// timestampPattern matches RFC 3339 timestamps.
var timestampPattern = regexp.MustCompile(`\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(\.\d+)?(Z|[+-]\d{2}:\d{2})`)

// normalizeCause removes the parts of a cause that change on every retry
// (numbers, timestamps, uids, resource versions), so a changed reason is
// recognized while a changing count is not mistaken for a new cause.
func normalizeCause(cause string) string {
	s := timestampPattern.ReplaceAllString(cause, "T")
	s = uidPattern.ReplaceAllString(s, "UID")
	s = hexPattern.ReplaceAllString(s, "HEX")
	s = strings.ReplaceAll(s, "resourceVersion", "rv")
	s = digitsPattern.ReplaceAllString(s, "N")
	return s
}

var digitsPattern = regexp.MustCompile(`\d+`)

// causeChanged reports whether the normalized cause is new for the entry. A
// new cause is recorded (the oldest forgotten beyond maxRateCauses).
func causeChanged(e *rateEntry, normalized string) bool {
	for i := range e.causes {
		if e.causes[i].normalized == normalized {
			e.causes[i].lastSeen = rateNow()
			return false
		}
	}
	if len(e.causes) >= maxRateCauses {
		// Forget the oldest cause so a rotating set of causes stays visible.
		oldest := 0
		for i, c := range e.causes {
			if c.lastSeen.Before(e.causes[oldest].lastSeen) {
				oldest = i
			}
		}
		e.causes = append(e.causes[:oldest], e.causes[oldest+1:]...)
	}
	e.causes = append(e.causes, rateCause{normalized: normalized, lastSeen: rateNow()})
	return true
}

// Succeeded reports that the operation of the key succeeded: the open
// failure episode of the key (and of every operation of the same object, when
// the key names the object first) is closed with one closing line. Call it at
// the end of a successful reconcile, with the object key of the reconcile.
func Succeeded(key string) {
	SucceededSince(key, rateNow().Add(time.Nanosecond))
}

// Now is the clock of the repetition control, for SucceededSince.
func Now() time.Time {
	return rateNow()
}

// SucceededSince is Succeeded for an operation that began at start and may end
// without an error although one of its steps failed and was reported: what was
// reported since start is still failing and stays open.
func SucceededSince(key string, start time.Time) {
	now := rateNow()

	rateMu.Lock()
	defer rateMu.Unlock()
	prefix := key + ":"
	for k, e := range rates {
		if k != key && !strings.HasPrefix(k, prefix) {
			continue
		}
		if !e.lastReport.Before(start) {
			continue
		}
		logRateClosed(k, e, now)
		delete(rates, k)
	}
}

// rateReport applies the repetition control to one report and writes the line
// when it is due.
func rateReport(logger logr.Logger, level Level, key, msg, cause string, kv []any) {
	now := rateNow()

	rateMu.Lock()
	// Drop entries whose reports stopped long ago; the failure is over but
	// its end was never observed through a success, so no closing line.
	for k, e := range rates {
		if now.Sub(e.lastReport) > rateDropAfter {
			delete(rates, k)
		}
	}
	rateCap()

	e := rates[key]
	normalized := normalizeCause(cause)
	changed := e != nil && causeChanged(e, normalized)
	if e == nil {
		e = &rateEntry{first: now, lastReport: now, lastLogged: now, count: 0, total: 1,
			logger: logger, level: level, msg: msg, cause: cause, kv: kv,
			causes: []rateCause{{normalized: normalized, lastSeen: now}}}
		rates[key] = e
		rateMu.Unlock()
		emit(logger, level, msg, errorOf(cause), withCause(kv, 0))
		return
	}

	e.lastReport = now
	e.total++
	// A changed cause is a new fact about the same failing operation: it is
	// logged at once, whatever the interval says.
	due := changed || now.Sub(e.lastLogged) >= rateInterval
	suppressed := e.count
	if due {
		// The current report is logged, not suppressed.
		e.count = 0
		e.lastLogged = now
		e.logger, e.level, e.msg, e.cause, e.kv = logger, level, msg, cause, kv
	} else {
		e.count++
	}
	rateMu.Unlock()

	if due {
		emit(logger, level, msg, errorOf(cause), withCause(kv, suppressed))
	}
}

// rateCap bounds the map size: when it is full, the stalest entry is
// dropped (silently, like an entry without reports). Called with the lock
// held.
func rateCap() {
	if len(rates) < maxRateEntries {
		return
	}
	var staleKey string
	var staleTime time.Time
	for k, e := range rates {
		if staleKey == "" || e.lastReport.Before(staleTime) {
			staleKey, staleTime = k, e.lastReport
		}
	}
	if staleKey != "" {
		delete(rates, staleKey)
	}
}

// logRateClosed writes the closing line of an ended failure. Called with the
// lock held.
func logRateClosed(key string, e *rateEntry, now time.Time) {
	closing := append([]any{}, e.kv...)
	closing = append(closing,
		"failureEnded", true,
		"total", e.total,
		"failedFor", now.Sub(e.first).String(),
	)
	if e.count > 0 {
		closing = append(closing, "suppressed", e.count)
	}
	emit(e.logger, LevelInfo, "failure ended: "+e.msg, nil, closing)
}

// errorOf rebuilds an error for emit from a masked cause string.
func errorOf(cause string) error {
	if cause == "" {
		return nil
	}
	return causeError(cause)
}

// withCause appends the suppressed count when reports were skipped.
func withCause(kv []any, suppressed int) []any {
	if suppressed <= 0 {
		return kv
	}
	out := append([]any{}, kv...)
	return append(out, "suppressed", suppressed)
}
