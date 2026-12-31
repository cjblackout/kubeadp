// Copyright Contributors to the kubeadp project

package server

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/go-logr/logr"

	"github.com/cjblackout/kubeadp/internal/logging"
)

// entry is one captured log line. Error lines use a level > 0 so they are
// distinguishable from the debug (V(1) -> level 1) and info (level 0) access
// lines.
type entry struct {
	level int
	msg   string
	kv    []any
}

// capSink records every line so a test can assert both what is logged and,
// just as important, what is not.
type capSink struct {
	mu      sync.Mutex
	entries []entry
}

func (c *capSink) Init(logr.RuntimeInfo)          {}
func (c *capSink) Enabled(int) bool               { return true }
func (c *capSink) WithValues(...any) logr.LogSink { return c }
func (c *capSink) WithName(string) logr.LogSink   { return c }
func (c *capSink) Info(level int, msg string, kv ...any) {
	c.mu.Lock()
	c.entries = append(c.entries, entry{level, msg, kv})
	c.mu.Unlock()
}
func (c *capSink) Error(err error, msg string, kv ...any) {
	c.mu.Lock()
	c.entries = append(c.entries, entry{100, msg, kv})
	c.mu.Unlock()
}

func (c *capSink) msgs() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]string, 0, len(c.entries))
	for _, e := range c.entries {
		out = append(out, e.msg)
	}
	return out
}

func (c *capSink) errors() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []string
	for _, e := range c.entries {
		if e.level == 100 {
			out = append(out, e.msg)
		}
	}
	return out
}

func (c *capSink) count(msg string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	n := 0
	for _, e := range c.entries {
		if e.msg == msg && (e.level == 0 || e.level == 1) {
			n++
		}
	}
	return n
}

// TestCancelledRequestIsNotAServerError verifies that a request whose caller
// went away (the browser cancelled) is never counted as a server error: the
// middleware does not write the "without a recorded cause" line for a
// cancelled request, even though the handler answered 500.
func TestCancelledRequestIsNotAServerError(t *testing.T) {
	sink := &capSink{}
	logging.SetBase(logr.New(sink))

	r := chi.NewRouter()
	r.Use(structuredLogger)
	r.Get("/boom", func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "boom", http.StatusInternalServerError)
	})

	req := httptest.NewRequest(http.MethodGet, "/boom", nil)
	ctx, cancel := context.WithCancel(req.Context())
	cancel() // the client is gone before the request is served
	req = req.WithContext(ctx)

	r.ServeHTTP(httptest.NewRecorder(), req)

	if errs := sink.errors(); len(errs) != 0 {
		t.Fatalf("cancelled request logged %d error lines: %v", len(errs), errs)
	}
}

// TestSuccessfulProbeIsNotLogged verifies a successful /health or /ready
// probe writes no access line at all: a quiet system stays quiet.
func TestSuccessfulProbeIsNotLogged(t *testing.T) {
	sink := &capSink{}
	logging.SetBase(logr.New(sink))

	r := chi.NewRouter()
	r.Use(structuredLogger)
	r.Get("/health", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })

	r.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/health", nil))

	if got := sink.count("http request") + sink.count("http write"); got != 0 {
		t.Fatalf("successful probe logged %d access line(s): %v", got, sink.msgs())
	}
}

// TestFailingProbeIsLoggedOnce verifies a probe that keeps failing writes one
// info line when it begins to fail and one when it passes again.
func TestFailingProbeIsLoggedOnce(t *testing.T) {
	sink := &capSink{}
	logging.SetBase(logr.New(sink))

	status := http.StatusServiceUnavailable
	r := chi.NewRouter()
	r.Use(structuredLogger)
	r.Get("/ready", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(status) })
	probe := func() {
		r.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/ready", nil))
	}

	probe()
	probe()
	probe()
	if n := sink.countAtLevel("the probe fails", 0); n != 1 {
		t.Fatalf("a failing probe wrote %d info lines, want 1: %v", n, sink.msgs())
	}
	status = http.StatusOK
	probe()
	probe()
	if n := sink.countAtLevel("the probe passes again", 0); n != 1 {
		t.Fatalf("the end of the failure wrote %d info lines, want 1: %v", n, sink.msgs())
	}
	if n := len(sink.msgs()); n != 2 {
		t.Fatalf("want 2 lines, got %d: %v", n, sink.msgs())
	}
}

// TestFailingReadIsAtInfo verifies a read that ends with a server error is
// visible at the default level.
func TestFailingReadIsAtInfo(t *testing.T) {
	sink := &capSink{}
	logging.SetBase(logr.New(sink))

	r := chi.NewRouter()
	r.Use(structuredLogger)
	r.Get("/items", func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "broken", http.StatusBadGateway)
	})
	r.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/items", nil))
	if n := sink.countAtLevel("http request", 0); n != 1 {
		t.Fatalf("a failing read wrote %d info lines, want 1: %v", n, sink.msgs())
	}
}

// TestWriteNamesTheUser verifies the access line names the caller that the
// authentication further in found.
func TestWriteNamesTheUser(t *testing.T) {
	sink := &capSink{}
	logging.SetBase(logr.New(sink))

	r := chi.NewRouter()
	r.Use(structuredLogger)
	r.Post("/items", func(w http.ResponseWriter, _ *http.Request) {
		logging.SetRequestUser(w, "alice")
		w.WriteHeader(http.StatusCreated)
	})
	r.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/items", nil))

	sink.mu.Lock()
	defer sink.mu.Unlock()
	for _, e := range sink.entries {
		if e.msg == "http write" && strings.Contains(fmt.Sprint(e.kv...), "alice") {
			return
		}
	}
	t.Fatalf("the access line does not name the user: %+v", sink.entries)
}

// countAtLevel returns how many lines with a given message were logged at a
// specific level.
func (c *capSink) countAtLevel(msg string, level int) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	n := 0
	for _, e := range c.entries {
		if e.msg == msg && e.level == level {
			n++
		}
	}
	return n
}

// TestReadAtDebugWriteAtInfo verifies a successful read runs at debug while a
// write that changes state is reported at info.
func TestReadAtDebugWriteAtInfo(t *testing.T) {
	sink := &capSink{}
	logging.SetBase(logr.New(sink))

	r := chi.NewRouter()
	r.Use(structuredLogger)
	r.Get("/items", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	r.Post("/items", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusCreated) })

	r.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/items", nil))
	if sink.count("http write") != 0 || sink.count("http request") != 1 {
		t.Fatalf("successful read should log exactly one debug access line: %v", sink.msgs())
	}

	sink.entries = nil
	r.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/items", nil))
	if sink.count("http request") != 0 || sink.count("http write") != 1 {
		t.Fatalf("successful write should log exactly one info access line: %v", sink.msgs())
	}
}
