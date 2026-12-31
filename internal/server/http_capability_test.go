// Copyright Contributors to the kubeadp project

package server

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	chimiddleware "github.com/go-chi/chi/v5/middleware"
	"github.com/go-logr/logr"
	"github.com/gorilla/websocket"

	"github.com/cjblackout/kubeadp/internal/logging"
)

// captureSink records the lines the logging package emits so a test can
// assert on levels and messages. It is a capture sink: WithValues and
// WithName return the sink itself.
type captureSink struct {
	mu      sync.Mutex
	entries []captureEntry
}

type captureEntry struct {
	level int // 100 marks an error line
	msg   string
}

func (s *captureSink) Init(logr.RuntimeInfo) {}
func (s *captureSink) Enabled(int) bool      { return true }
func (s *captureSink) Info(level int, msg string, kv ...any) {
	s.mu.Lock()
	s.entries = append(s.entries, captureEntry{level: level, msg: msg})
	s.mu.Unlock()
}
func (s *captureSink) Error(err error, msg string, kv ...any) {
	s.mu.Lock()
	s.entries = append(s.entries, captureEntry{level: 100, msg: msg})
	s.mu.Unlock()
}
func (s *captureSink) WithValues(kv ...any) logr.LogSink { return s }
func (s *captureSink) WithName(name string) logr.LogSink { return s }

func (s *captureSink) lines() []captureEntry {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]captureEntry(nil), s.entries...)
}

func (s *captureSink) errorCount() int {
	n := 0
	for _, e := range s.lines() {
		if e.level == 100 {
			n++
		}
	}
	return n
}

// newCapabilityTestServer assembles the real public middleware chain (the
// same middlewares setupRoutes uses, in the same order) around a test router
// and serves it over a real HTTP/1.1 server.
func newCapabilityTestServer(t *testing.T, register func(r chi.Router)) (*httptest.Server, *captureSink) {
	t.Helper()
	sink := &captureSink{}
	oldBase := logging.Base()
	t.Cleanup(func() { logging.SetBase(oldBase) })
	logging.SetBase(logr.New(sink))

	r := chi.NewRouter()
	r.Use(chimiddleware.RequestID)
	r.Use(structuredLogger)
	r.Use(logging.Recoverer)
	r.Use(timeoutUnlessStreaming(60 * time.Second))
	register(r)
	srv := httptest.NewServer(r)
	t.Cleanup(srv.Close)
	return srv, sink
}

// TestEventStreamDeliversBeforeTheHandlerEnds proves the middleware chain
// preserves http.Flusher: a streaming handler's first event reaches the
// client while the handler is still running.
func TestEventStreamDeliversBeforeTheHandlerEnds(t *testing.T) {
	var finished atomic.Bool
	srv, _ := newCapabilityTestServer(t, func(r chi.Router) {
		r.Get("/api/v1/namespaces/{namespace}/jobs/{name}/log", func(w http.ResponseWriter, r *http.Request) {
			flusher, ok := w.(http.Flusher)
			if !ok {
				t.Error("the response writer must implement http.Flusher")
				return
			}
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("data: first\n\n"))
			flusher.Flush()
			<-r.Context().Done() // hold the handler open until the client leaves
			finished.Store(true)
		})
	})

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/api/v1/namespaces/ns1/jobs/j1/log", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.Proto != "HTTP/1.1" {
		t.Errorf("proto = %s, want HTTP/1.1", resp.Proto)
	}
	buf := make([]byte, 32)
	n, err := resp.Body.Read(buf)
	if err != nil || !strings.Contains(string(buf[:n]), "data: first") {
		t.Fatalf("first event = %q, err %v; the event must arrive before the handler ends", string(buf[:n]), err)
	}
	if finished.Load() {
		t.Error("the handler must still be running when the first event arrives")
	}
	cancel() // client leaves, the handler unblocks
	deadline := time.Now().Add(5 * time.Second)
	for !finished.Load() && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if !finished.Load() {
		t.Error("the handler did not finish after the client left")
	}
}

// TestTerminalWebSocketUpgradeWorks proves the middleware chain preserves
// http.Hijacker: a terminal handler can upgrade the connection to a
// WebSocket and echo a message.
func TestTerminalWebSocketUpgradeWorks(t *testing.T) {
	srv, _ := newCapabilityTestServer(t, func(r chi.Router) {
		r.Get("/api/v1/namespaces/{namespace}/agentsessions/{name}/terminal", func(w http.ResponseWriter, r *http.Request) {
			upgrader := websocket.Upgrader{
				CheckOrigin: func(*http.Request) bool { return true },
			}
			conn, err := upgrader.Upgrade(w, r, nil)
			if err != nil {
				t.Errorf("websocket upgrade failed: %v", err)
				return
			}
			defer conn.Close()
			for {
				mt, msg, err := conn.ReadMessage()
				if err != nil {
					return
				}
				if err := conn.WriteMessage(mt, msg); err != nil {
					return
				}
			}
		})
	})

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/api/v1/namespaces/ns1/agentsessions/s1/terminal"
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()
	if err := conn.WriteMessage(websocket.TextMessage, []byte("ping")); err != nil {
		t.Fatalf("write: %v", err)
	}
	conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	_, msg, err := conn.ReadMessage()
	if err != nil || string(msg) != "ping" {
		t.Fatalf("echo = %q, err %v; the upgrade and the echo must work", string(msg), err)
	}
}

// TestPanicInAStreamLogsOnceWithoutRewriting proves a panic after the
// response started is logged once with a stack and does not rewrite the
// answer: the client keeps the bytes it already received.
func TestPanicInAStreamLogsOnceWithoutRewriting(t *testing.T) {
	srv, sink := newCapabilityTestServer(t, func(r chi.Router) {
		r.Get("/api/v1/namespaces/{namespace}/jobs/{name}/log", func(w http.ResponseWriter, r *http.Request) {
			flusher := w.(http.Flusher)
			_, _ = w.Write([]byte("chunk-1"))
			flusher.Flush()
			panic("stream boom")
		})
	})

	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, srv.URL+"/api/v1/namespaces/ns1/jobs/j1/log", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 64)
	n, _ := resp.Body.Read(buf)
	resp.Body.Close()
	if !strings.Contains(string(buf[:n]), "chunk-1") {
		t.Fatalf("streamed body = %q, want chunk-1 before the panic", string(buf[:n]))
	}

	deadline := time.Now().Add(5 * time.Second)
	for sink.errorCount() == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	lines := sink.lines()
	errorsSeen := 0
	for _, e := range lines {
		if e.level == 100 {
			errorsSeen++
			if e.msg != "panic while serving the request" {
				t.Errorf("error line = %q, want the panic message", e.msg)
			}
		}
	}
	if errorsSeen != 1 {
		t.Fatalf("error lines = %d, want exactly 1", errorsSeen)
	}
}

// TestErrAbortHandlerIsNotAnError proves http.ErrAbortHandler is re-panicked
// for net/http to handle: the connection is dropped quietly and no error
// line is written.
func TestErrAbortHandlerIsNotAnError(t *testing.T) {
	srv, sink := newCapabilityTestServer(t, func(r chi.Router) {
		r.Get("/api/v1/namespaces/{namespace}/jobs/{name}/log", func(w http.ResponseWriter, r *http.Request) {
			panic(http.ErrAbortHandler)
		})
	})

	resp, err := http.Get(srv.URL + "/api/v1/namespaces/ns1/jobs/j1/log")
	if err == nil {
		resp.Body.Close()
	}
	// Either an error (connection dropped) or an empty answer is fine; what
	// matters is that the middleware did not log an error or answer 500.
	time.Sleep(200 * time.Millisecond)
	if sink.errorCount() != 0 {
		t.Errorf("error lines = %d, want 0 for http.ErrAbortHandler", sink.errorCount())
	}
}

// TestClientGoneIsNotAnError proves a client that went away (canceled
// request, broken pipe) is logged at debug as ignored, not as an error.
func TestClientGoneIsNotAnError(t *testing.T) {
	srv, sink := newCapabilityTestServer(t, func(r chi.Router) {
		r.Get("/api/v1/namespaces/{namespace}/jobs/{name}/log", func(w http.ResponseWriter, r *http.Request) {
			flusher := w.(http.Flusher)
			_, _ = w.Write([]byte("open"))
			flusher.Flush() // the client sees the open stream
			<-r.Context().Done()
			panic(errors.New("write tcp 1.2.3.4:5->5.6.7.8:6: broken pipe"))
		})
	})

	ctx, cancel := context.WithCancel(context.Background())
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/api/v1/namespaces/ns1/jobs/j1/log", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 16)
	n, _ := resp.Body.Read(buf)
	resp.Body.Close()
	if !strings.Contains(string(buf[:n]), "open") {
		t.Fatalf("streamed body = %q, want open", string(buf[:n]))
	}
	cancel() // the client goes away
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		lines := sink.lines()
		hasDebug := false
		hasError := false
		for _, e := range lines {
			if e.msg == "request aborted by the client" {
				hasDebug = true
			}
			if e.level == 100 {
				hasError = true
			}
		}
		if hasDebug {
			if hasError {
				t.Error("a client that went away must not be logged as an error")
			}
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Error("the aborted request was not logged at debug")
}
