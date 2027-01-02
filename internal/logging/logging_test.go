// Copyright Contributors to the kubeadp project

package logging

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-logr/logr"
)

// testSink captures logr calls so tests can inspect the emitted lines. It is
// a capture sink: WithValues and WithName mutate and return the sink itself
// so every line recorded afterwards carries the request fields.
type testSink struct {
	mu      sync.Mutex
	entries []testEntry
	baseKV  []any
	name    string
}

type testEntry struct {
	level int
	name  string
	msg   string
	err   error
	kv    []any
}

func (s *testSink) Init(logr.RuntimeInfo) {}
func (s *testSink) Enabled(int) bool      { return true }
func (s *testSink) Info(l int, msg string, kv ...any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.entries = append(s.entries, testEntry{level: l, name: s.name, msg: msg,
		kv: append(append([]any{}, s.baseKV...), kv...)})
}
func (s *testSink) Error(err error, msg string, kv ...any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.entries = append(s.entries, testEntry{level: 100, name: s.name, msg: msg, err: err,
		kv: append(append([]any{}, s.baseKV...), kv...)})
}
func (s *testSink) WithValues(kv ...any) logr.LogSink {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.baseKV = append(s.baseKV, kv...)
	return s
}
func (s *testSink) WithName(name string) logr.LogSink {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.name == "" {
		s.name = name
	} else {
		s.name = s.name + "/" + name
	}
	return s
}

func testLogger() (*testSink, logr.Logger) {
	sink := &testSink{}
	return sink, logr.New(sink)
}

func (s *testSink) lines() []testEntry {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]testEntry{}, s.entries...)
}

func findKV(t *testing.T, kv []any, key string) any {
	t.Helper()
	for i := 0; i+1 < len(kv); i += 2 {
		if kv[i] == key {
			return kv[i+1]
		}
	}
	return nil
}

func TestLogLevels(t *testing.T) {
	sink, logger := testLogger()
	Log(logger, LevelDebug, "detail", nil)
	Log(logger, LevelInfo, "state", nil)
	Log(logger, LevelWarn, "degraded", nil)
	Log(logger, LevelError, "lost", errors.New("boom"))
	lines := sink.lines()
	if len(lines) != 4 {
		t.Fatalf("want 4 lines, got %d", len(lines))
	}
	if lines[0].level != 1 {
		t.Errorf("debug line level = %d, want 1 (V(1))", lines[0].level)
	}
	if lines[1].level != 0 {
		t.Errorf("info line level = %d, want 0", lines[1].level)
	}
	if lines[2].level != -1 {
		t.Errorf("warn line level = %d, want -1 (zapr maps it to the zap warn level)", lines[2].level)
	}
	if lines[3].level != 100 {
		t.Errorf("error line level = %d, want an error call", lines[3].level)
	}
	if lines[3].err == nil || lines[3].err.Error() != "boom" {
		t.Errorf("error line cause = %v, want boom", lines[3].err)
	}
}

func TestObjectFieldIsFlattened(t *testing.T) {
	sink, logger := testLogger()
	Log(logger, LevelError, "lost", errors.New("boom"),
		Object("Agent", "ns1", "alpha"), Action("gave-up"), Attempt(2), NextRetry(30*time.Second), Hint("check the quota"))
	kv := sink.lines()[0].kv
	for key, want := range map[string]any{
		"objectKind": "Agent", "namespace": "ns1", "objectName": "alpha",
		"action": "gave-up", "attempt": 2, "nextRetry": "30s",
		"hint": "check the quota",
	} {
		if got := findKV(t, kv, key); got != want {
			t.Errorf("field %s = %v, want %v", key, got, want)
		}
	}
}

func TestMaskSecrets(t *testing.T) {
	raw, err := os.ReadFile("../../tests/testdata/log_masking_cases.json")
	if err != nil {
		t.Fatalf("read shared log_masking_cases.json: %v", err)
	}
	var cases []struct {
		Input string `json:"input"`
		Want  string `json:"want"`
	}
	if err := json.Unmarshal(raw, &cases); err != nil {
		t.Fatalf("parse shared log_masking_cases.json: %v", err)
	}
	for _, c := range cases {
		if got := maskSecrets(c.Input); got != c.Want {
			t.Errorf("maskSecrets(%q) = %q, want %q", c.Input, got, c.Want)
		}
	}
}

// TestEmitCarriesTheCauseOnEveryLevel proves every level carries the masked
// and cut cause: error lines under the zap error argument, warn, info and
// debug lines in the error field.
func TestEmitCarriesTheCauseOnEveryLevel(t *testing.T) {
	secretErr := errors.New("connect https://u:p@host failed with token Bearer abc.def.ghi")

	for level, name := range map[Level]string{
		LevelError: "error", LevelWarn: "warn", LevelInfo: "info", LevelDebug: "debug",
	} {
		sink := &testSink{}
		logger := logr.New(sink)
		Log(logger, level, "test operation", secretErr, Object("Job", "ns1", "j1"))
		lines := sink.lines()
		if len(lines) != 1 {
			t.Fatalf("%s: want 1 line, got %d", name, len(lines))
		}
		masked := "connect https://u:[redacted]@host failed with token Bearer [redacted]"
		if level == LevelError {
			if lines[0].err == nil || lines[0].err.Error() != masked {
				t.Errorf("%s: cause = %v, want %q", name, lines[0].err, masked)
			}
			continue
		}
		if got := findKV(t, lines[0].kv, "error"); got != masked {
			t.Errorf("%s: error field = %v, want %q", name, got, masked)
		}
	}
}

func TestErrorValueTruncatesAndMasks(t *testing.T) {
	long := strings.Repeat("x", 10*1024)
	got := ErrorValue(errors.New(long))
	if len(got) > maxErrorBytes+32 {
		t.Errorf("error value %d bytes, want <= %d plus marker", len(got), maxErrorBytes)
	}
	if !strings.HasSuffix(got, "...[truncated]") {
		t.Errorf("truncated value lacks the marker: %q", got[len(got)-30:])
	}
	masked := ErrorValue(errors.New("token=supersecret-value"))
	if strings.Contains(masked, "supersecret-value") {
		t.Errorf("error value leaked the secret: %q", masked)
	}
	if ErrorValue(nil) != "" {
		t.Error("ErrorValue(nil) should be empty")
	}
}

func TestFailRepetitionControl(t *testing.T) {
	sink, logger := testLogger()
	now := time.Unix(1700000000, 0)
	oldNow := rateNow
	rateNow = func() time.Time { return now }
	defer func() { rateNow = oldNow }()
	resetRates()

	key := "test op / alpha"
	// First report logs at once.
	Fail(logger, LevelError, key, "agent failed", errors.New("boom"))
	// Rapid reports are counted, not logged.
	Fail(logger, LevelError, key, "agent failed", errors.New("boom"))
	Fail(logger, LevelError, key, "agent failed", errors.New("boom"))
	lines := sink.lines()
	if len(lines) != 1 {
		t.Fatalf("want 1 line after the first report, got %d", len(lines))
	}
	// After the interval the next report logs with the suppressed count.
	now = now.Add(rateInterval)
	Fail(logger, LevelError, key, "agent failed", errors.New("boom"))
	lines = sink.lines()
	if len(lines) != 2 {
		t.Fatalf("want 2 lines after the interval, got %d", len(lines))
	}
	if got := findKV(t, lines[1].kv, "suppressed"); got != 2 {
		t.Errorf("suppressed = %v, want 2", got)
	}
	// A different key logs independently.
	Fail(logger, LevelWarn, "test op / beta", "agent degraded", nil, Action("degraded"))
	if len(sink.lines()) != 3 {
		t.Fatalf("a different key must log independently")
	}
	// A failure that repeats every eleven minutes is NOT announced as ended:
	// each new report keeps the episode open and logs with the count.
	now = now.Add(11 * time.Minute)
	Fail(logger, LevelError, "test op / beta", "agent degraded", nil)
	for _, l := range sink.lines() {
		if strings.HasPrefix(l.msg, "failure ended: ") {
			t.Error("an episode with fresh reports must not be closed by a sweep")
		}
	}
	// The end of the failure is written when the operation succeeds.
	Succeeded("test op / beta")
	closed := 0
	for _, l := range sink.lines() {
		if strings.HasPrefix(l.msg, "failure ended: ") {
			closed++
		}
	}
	if closed != 1 {
		t.Fatalf("closing lines after Succeeded = %d, want 1", closed)
	}
	// The closed episode stays closed: a further Succeeded is silent.
	before := len(sink.lines())
	Succeeded("test op / beta")
	if len(sink.lines()) != before {
		t.Error("a succeeded key must not log again")
	}
}

// A reconcile that reports a failure, plans a later attempt and returns without
// an error has not ended the failure.
func TestSucceededSinceKeepsWhatJustFailed(t *testing.T) {
	sink, logger := testLogger()
	now := time.Unix(1700000000, 0)
	oldNow := rateNow
	rateNow = func() time.Time { return now }
	defer func() { rateNow = oldNow }()

	const object = "reconcile:demo/agent"
	for range 3 {
		start := Now()
		Fail(logger, LevelError, object+":apply the projects", "apply the projects", errors.New("project not found"))
		SucceededSince(object, start)
		now = now.Add(30 * time.Second)
	}
	if lines := sink.lines(); len(lines) != 1 {
		t.Fatalf("three attempts of one lasting failure wrote %d lines, want 1: %v", len(lines), lines)
	}
	SucceededSince(object, Now())
	lines := sink.lines()
	if len(lines) != 2 || !strings.HasPrefix(lines[1].msg, "failure ended: ") {
		t.Fatalf("lines after a clean attempt = %v, want one closing line", lines)
	}
}

// TestGroupedInfoRefusalGrouped verifies that repeated identical 4xx refusals at
// info level, grouped per (caller, permission), produce one line instead of one
// per request, while a different caller or permission logs independently.
func TestGroupedInfoRefusalGrouped(t *testing.T) {
	sink, logger := testLogger()
	now := time.Unix(1700000000, 0)
	oldNow := rateNow
	rateNow = func() time.Time { return now }
	defer func() { rateNow = oldNow }()
	resetRates()

	key := "refusal:alice/jobs/create"
	Grouped(logger, LevelInfo, key, "refuse the request: the caller is not allowed", errors.New("Forbidden: missing permission"), Str("user", "alice"))
	Grouped(logger, LevelInfo, key, "refuse the request: the caller is not allowed", errors.New("Forbidden: missing permission"), Str("user", "alice"))
	Grouped(logger, LevelInfo, key, "refuse the request: the caller is not allowed", errors.New("Forbidden: missing permission"), Str("user", "alice"))
	if n := len(sink.lines()); n != 1 {
		t.Fatalf("want 1 refusal line for repeated identical calls, got %d", n)
	}
	// A different caller for the same permission logs independently.
	Grouped(logger, LevelInfo, "refusal:bob/jobs/create", "refuse the request: the caller is not allowed", errors.New("Forbidden: missing permission"), Str("user", "bob"))
	if n := len(sink.lines()); n != 2 {
		t.Fatalf("a different user must log independently, got %d lines", n)
	}
}

// TestFailChangedCauseLogsAtOnce proves a changed cause is a new fact: it
// logs immediately even inside the rate interval, and the comparison ignores
// numbers, timestamps, uids and resource versions.
func TestFailChangedCauseLogsAtOnce(t *testing.T) {
	sink, logger := testLogger()
	now := time.Unix(1700000000, 0)
	oldNow := rateNow
	rateNow = func() time.Time { return now }
	defer func() { rateNow = oldNow }()
	resetRates()

	key := "test op / gamma"
	Fail(logger, LevelError, key, "job failed", errors.New("write conflict 17 for uid 8f0e1d2c-3b4a-4f5e-867d-90a1b2c3d4e5"))
	now = now.Add(time.Minute)
	Fail(logger, LevelError, key, "job failed", errors.New("write conflict 42 for uid 8f0e1d2c-3b4a-4f5e-867d-90a1b2c3d4e5"))
	if got := len(sink.lines()); got != 1 {
		t.Fatalf("only the counters changed: lines = %d, want 1", got)
	}
	now = now.Add(time.Minute)
	Fail(logger, LevelError, key, "job failed", errors.New("the agent is unreachable"))
	if got := len(sink.lines()); got != 2 {
		t.Fatalf("a changed cause must log at once: lines = %d, want 2", got)
	}
}

// TestFailCauseListIsBounded proves at most five different causes are tracked
// per key: a rotating sixth cause still logs (it is a change), and the oldest
// cause is forgotten.
func TestFailCauseListIsBounded(t *testing.T) {
	sink, logger := testLogger()
	now := time.Unix(1700000000, 0)
	oldNow := rateNow
	rateNow = func() time.Time { return now }
	defer func() { rateNow = oldNow }()
	resetRates()

	key := "test op / delta"
	for i := 0; i < maxRateCauses+2; i++ {
		Fail(logger, LevelError, key, "job failed", errors.New(string(rune('a'+i))+"-cause"))
		now = now.Add(time.Second)
	}
	if got := len(sink.lines()); got != maxRateCauses+2 {
		t.Errorf("each changed cause logs: lines = %d, want %d", got, maxRateCauses+2)
	}
}

// TestRateEntriesDropSilentlyAndAreCapped proves an entry without reports for
// an hour is dropped without a closing line, and the map never grows beyond
// maxRateEntries.
func TestRateEntriesDropSilentlyAndAreCapped(t *testing.T) {
	sink, logger := testLogger()
	now := time.Unix(1700000000, 0)
	oldNow := rateNow
	rateNow = func() time.Time { return now }
	defer func() { rateNow = oldNow }()
	resetRates()

	Fail(logger, LevelError, "test op / drop", "agent failed", errors.New("boom"))
	now = now.Add(rateDropAfter + time.Minute)
	Fail(logger, LevelError, "test op / other", "agent failed", errors.New("boom"))
	for _, l := range sink.lines() {
		if strings.HasPrefix(l.msg, "failure ended: ") {
			t.Error("a silently dropped entry must not write a closing line")
		}
	}

	oldMax := maxRateEntries
	maxRateEntries = 2
	defer func() { maxRateEntries = oldMax }()
	resetRates()
	Fail(logger, LevelError, "test op / c1", "agent failed", errors.New("1"))
	Fail(logger, LevelError, "test op / c2", "agent failed", errors.New("2"))
	now = now.Add(rateInterval)
	Fail(logger, LevelError, "test op / c3", "agent failed", errors.New("3"))
	rateMu.Lock()
	size := len(rates)
	rateMu.Unlock()
	if size > 2 {
		t.Errorf("rate map size = %d, want <= maxRateEntries", size)
	}
}

func resetRates() {
	rateMu.Lock()
	defer rateMu.Unlock()
	rates = map[string]*rateEntry{}
}

func TestFailWithoutKeyBehavesLikeLog(t *testing.T) {
	sink, logger := testLogger()
	Fail(logger, LevelError, "", "agent failed", errors.New("boom"))
	Fail(logger, LevelError, "", "agent failed", errors.New("boom"))
	if len(sink.lines()) != 2 {
		t.Fatalf("two failures without a key must log twice, got %d", len(sink.lines()))
	}
}

func TestFailInfoAndDebugSkipRepetitionControl(t *testing.T) {
	sink, logger := testLogger()
	Fail(logger, LevelInfo, "k", "state", nil)
	Fail(logger, LevelInfo, "k", "state", nil)
	if len(sink.lines()) != 2 {
		t.Fatalf("info lines are not rate limited, got %d lines", len(sink.lines()))
	}
}

func TestRequestFailureLevelMapping(t *testing.T) {
	cases := []struct {
		status int
		level  Level
		action string
	}{
		{502, LevelError, "gave-up"},
		{503, LevelError, "gave-up"},
		{409, LevelDebug, "ignored"},
		{429, LevelWarn, "retry"},
		{404, LevelInfo, "ignored"},
		{403, LevelInfo, "ignored"},
		{200, LevelDebug, ""},
	}
	for _, c := range cases {
		level, action := requestFailureLevel(c.status)
		if level != c.level || action != c.action {
			t.Errorf("requestFailureLevel(%d) = (%v, %q), want (%v, %q)", c.status, level, action, c.level, c.action)
		}
	}
}

// testWriter returns a response writer registered with request state the way
// the logging middleware builds it, plus the request it serves.
func testWriter(t *testing.T, method, target string) (http.ResponseWriter, *http.Request) {
	t.Helper()
	req := httptest.NewRequest(method, target, nil)
	req = req.WithContext(WithRequestID(req.Context(), "req-test-1"))
	w := httptest.NewRecorder()
	WrapRequestResponse(w, req)
	t.Cleanup(func() { ReleaseRequestResponse(w) })
	return w, req
}

func TestLogRequestFailureWithoutRegistrationIsSilent(t *testing.T) {
	w := httptest.NewRecorder()
	LogRequestFailure(w, 502, "worker call failed", "dial refused")
	// The test is that this does not panic and logs nothing anywhere.
}

func TestLogRequestFailureWritesLineAndMarks(t *testing.T) {
	sink := &testSink{}
	oldBase := Base()
	SetBase(logr.New(sink))
	defer func() { SetBase(oldBase) }()

	w, _ := testWriter(t, "POST", "/api/v1/namespaces/ns1/jobs/j1/kill")
	SetRequestUser(w, "alice")

	LogRequestFailure(w, 502, "worker call failed", "connection refused")
	if !RequestFailureLogged(w) {
		t.Error("a 5xx failure line must mark the request state as failure-logged")
	}
	lines := sink.lines()
	if len(lines) != 1 {
		t.Fatalf("want exactly 1 line, got %d", len(lines))
	}
	kv := lines[0].kv
	checks := map[string]any{
		"method": "POST", "route": "/api/v1/namespaces/ns1/jobs/j1/kill",
		"user": "alice", "status": 502, "action": "gave-up",
	}
	for k, want := range checks {
		if got := findKV(t, kv, k); got != want {
			t.Errorf("field %s = %v, want %v", k, got, want)
		}
	}
	if lines[0].err == nil || lines[0].err.Error() != "connection refused" {
		t.Errorf("cause = %v, want connection refused", lines[0].err)
	}

	// A 4xx logs at info and does not mark the failure.
	sink2 := &testSink{}
	SetBase(logr.New(sink2))
	w2, _ := testWriter(t, "POST", "/api/v1/namespaces/ns1/jobs/j1/kill")
	LogRequestFailure(w2, 404, "job not found", "no such job")
	if RequestFailureLogged(w2) {
		t.Error("a 4xx must not mark the failure-logged state")
	}
	if got := sink2.lines()[0].level; got != 0 {
		t.Errorf("4xx level = %d, want 0 (info)", got)
	}

	// A 409 logs at debug, no error field.
	sink3 := &testSink{}
	SetBase(logr.New(sink3))
	w3, _ := testWriter(t, "POST", "/api/v1/namespaces/ns1/jobs/j1/kill")
	LogRequestFailure(w3, 409, "job already finished", "conflict")
	if got := sink3.lines()[0].level; got != 1 {
		t.Errorf("409 level = %d, want 1 (debug)", got)
	}
}

// TestReleasedWriterIsSilent proves the registry entry dies with the request:
// after the release, the same writer logs nothing and reports no state.
func TestReleasedWriterIsSilent(t *testing.T) {
	sink := &testSink{}
	oldBase := Base()
	SetBase(logr.New(sink))
	defer func() { SetBase(oldBase) }()

	w, _ := testWriter(t, "GET", "/api/v1/jobs")
	ReleaseRequestResponse(w)
	LogRequestFailure(w, 502, "late answer", "boom")
	if len(sink.lines()) != 0 {
		t.Errorf("lines = %d, want 0 after release", len(sink.lines()))
	}
}

func TestRouteUsesTheChiPatternAndRedactsTheToken(t *testing.T) {
	r := chi.NewRouter()
	r.Get("/api/v1/namespaces/{namespace}/jobs/{name}/log", func(w http.ResponseWriter, r *http.Request) {
		if got := Route(r); got != "/api/v1/namespaces/{namespace}/jobs/{name}/log" {
			t.Errorf("Route = %q, want the pattern", got)
		}
		params := RouteParams(r, "token")
		if params["namespace"] != "ns1" || params["name"] != "j1" {
			t.Errorf("RouteParams = %v, want namespace and name", params)
		}
	})
	r.Get("/s/{token}/terminal", func(w http.ResponseWriter, r *http.Request) {
		params := RouteParams(r, "token")
		if _, ok := params["token"]; ok {
			t.Error("the token parameter must never be reported")
		}
		if got := Route(r); strings.Contains(got, "secret-token") {
			t.Errorf("Route = %q leaks the token", got)
		}
	})
	r.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "/s/secret-token/terminal", nil))
	r.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "/api/v1/namespaces/ns1/jobs/j1/log", nil))
	// Without a matched route the redacted path is used.
	req := httptest.NewRequest("GET", "/s/secret-token/terminal", nil)
	if got := Route(req); strings.Contains(got, "secret-token") {
		t.Errorf("Route fallback = %q leaks the token", got)
	}
}

func TestRecovererAnswers500AndLogsStack(t *testing.T) {
	sink := &testSink{}
	oldBase := Base()
	SetBase(logr.New(sink))
	defer func() { SetBase(oldBase) }()

	handler := Recoverer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		panic("boom in handler")
	}))
	rec := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/api/v1/jobs", nil)
	req = req.WithContext(WithRequestID(req.Context(), "req-test-1"))
	WrapRequestResponse(rec, req)
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusInternalServerError {
		t.Errorf("panic answer status = %d, want 500", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "InternalError") {
		t.Errorf("panic answer body = %q, want the JSON error shape", rec.Body.String())
	}
	if !RequestFailureLogged(rec) {
		t.Error("the panic line must mark the failure-logged state")
	}
	lines := sink.lines()
	if len(lines) != 1 || lines[0].level != 100 {
		t.Fatalf("want exactly 1 error line, got %d", len(lines))
	}
	stack := findKV(t, lines[0].kv, "stack")
	if stack == nil || !strings.Contains(stack.(string), "TestRecovererAnswers500AndLogsStack") {
		t.Errorf("stack field missing or wrong: %v", stack)
	}
	if got := findKV(t, lines[0].kv, "action"); got != "gave-up" {
		t.Errorf("action = %v, want gave-up", got)
	}
	if lines[0].err == nil || !strings.Contains(lines[0].err.Error(), "boom in handler") {
		t.Errorf("cause = %v, want the panic value", lines[0].err)
	}
}

func TestCapLevelsCapsVerbosity(t *testing.T) {
	sink, logger := testLogger()
	capped := CapLevels(logger)
	capped.V(8).Info("Response Body", "body", "secret")
	if capped.V(3).Enabled() {
		t.Error("verbosity 3 is enabled")
	}
	capped.V(2).Info("more detail")
	capped.V(1).Info("detail")
	capped.Info("state")
	Log(capped, LevelWarn, "degraded", nil)
	capped.Error(errors.New("boom"), "lost")
	lines := sink.lines()
	if len(lines) != 5 {
		t.Fatalf("want 5 lines, got %d", len(lines))
	}
	levels := []int{}
	for _, l := range lines {
		levels = append(levels, l.level)
	}
	// logr clamps a direct V(-1) call to 0, so the warn path is exercised
	// through the helper, which reaches the sink at level -1.
	want := []int{1, 1, 0, -1, 100}
	for i := range want {
		if levels[i] != want[i] {
			t.Errorf("line %d level = %d, want %d", i, levels[i], want[i])
		}
	}
}

func TestRequestIDRoundTrip(t *testing.T) {
	ctx := WithRequestID(t.Context(), "req-1")
	if got := RequestIDFromContext(ctx); got != "req-1" {
		t.Errorf("request id = %q, want req-1", got)
	}
	if got := RequestIDFromContext(t.Context()); got != "" {
		t.Errorf("request id without storage = %q, want empty", got)
	}
}
