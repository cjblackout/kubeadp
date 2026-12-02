// Copyright Contributors to the kubeadp project

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"k8s.io/client-go/rest"
)

func TestSessionTerminalWSURL(t *testing.T) {
	cases := []struct {
		name    string
		server  string
		ns      string
		session string
		rw      bool
		want    string
		wantErr bool
	}{
		{
			name:    "http read-only",
			server:  "http://kubeadp-server.default.svc.cluster.local:2746",
			ns:      "default",
			session: "sess-1",
			rw:      false,
			want:    "ws://kubeadp-server.default.svc.cluster.local:2746/api/v1/namespaces/default/agentsessions/sess-1/terminal?mode=ro",
		},
		{
			name:    "https read-write",
			server:  "https://kubeadp.example.com",
			ns:      "prod",
			session: "sess-2",
			rw:      true,
			want:    "wss://kubeadp.example.com/api/v1/namespaces/prod/agentsessions/sess-2/terminal?mode=rw",
		},
		{
			name:    "trailing slash",
			server:  "http://localhost:2746/",
			ns:      "default",
			session: "s",
			rw:      false,
			want:    "ws://localhost:2746/api/v1/namespaces/default/agentsessions/s/terminal?mode=ro",
		},
		{
			name:    "already ws",
			server:  "ws://localhost:2746",
			ns:      "default",
			session: "s",
			rw:      true,
			want:    "ws://localhost:2746/api/v1/namespaces/default/agentsessions/s/terminal?mode=rw",
		},
		{
			name:    "bad scheme",
			server:  "ftp://example.com",
			ns:      "default",
			session: "s",
			rw:      false,
			wantErr: true,
		},
		{
			name:    "empty url",
			server:  "",
			ns:      "default",
			session: "s",
			rw:      false,
			wantErr: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := sessionTerminalWSURL(tc.server, tc.ns, tc.session, tc.rw)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error, got %q", got)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestKubeconfigBearerToken(t *testing.T) {
	if got := kubeconfigBearerToken(nil); got != "" {
		t.Fatalf("expected empty token for nil config, got %q", got)
	}
	if got := kubeconfigBearerToken(&rest.Config{}); got != "" {
		t.Fatalf("expected empty token for empty config, got %q", got)
	}
	if got := kubeconfigBearerToken(&rest.Config{BearerToken: "tok-123"}); got != "tok-123" {
		t.Fatalf("expected tok-123, got %q", got)
	}

	dir := t.TempDir()
	file := filepath.Join(dir, "token")
	if err := os.WriteFile(file, []byte("file-token\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := &rest.Config{BearerTokenFile: file}
	if got := kubeconfigBearerToken(cfg); got != "file-token" {
		t.Fatalf("expected file-token, got %q", got)
	}
}

type recordingObserver struct {
	output []byte
	states []sessionStateFrame
	errs   []string
}

func (o *recordingObserver) onBinaryOutput(data []byte) {
	o.output = append(o.output, data...)
}

func (o *recordingObserver) onState(s sessionStateFrame) {
	o.states = append(o.states, s)
}

func (o *recordingObserver) onErrorFrame(code, message string) {
	o.errs = append(o.errs, code+": "+message)
}

func TestDispatchSessionFrame(t *testing.T) {
	t.Run("state frame", func(t *testing.T) {
		obs := &recordingObserver{}
		data := []byte(`{"type":"state","status":"running","pid":4242,"restart_count":1,"uptime_secs":120,"last_exit_reason":"exit status 1"}`)
		dispatchSessionFrame(data, obs)
		if len(obs.states) != 1 {
			t.Fatalf("expected 1 state, got %d", len(obs.states))
		}
		s := obs.states[0]
		if s.Status != "running" || s.PID == nil || *s.PID != 4242 || s.RestartCount == nil || *s.RestartCount != 1 ||
			s.UptimeSecs == nil || *s.UptimeSecs != 120 || s.LastExitReason != "exit status 1" {
			t.Fatalf("unexpected state: %+v", s)
		}
	})

	t.Run("error frame", func(t *testing.T) {
		obs := &recordingObserver{}
		dispatchSessionFrame([]byte(`{"type":"error","code":"writer_busy","message":"another writer"}`), obs)
		if len(obs.errs) != 1 || obs.errs[0] != "writer_busy: another writer" {
			t.Fatalf("unexpected errors: %v", obs.errs)
		}
	})

	t.Run("unknown type ignored", func(t *testing.T) {
		obs := &recordingObserver{}
		dispatchSessionFrame([]byte(`{"type":"bogus"}`), obs)
		if len(obs.states) != 0 || len(obs.errs) != 0 {
			t.Fatalf("expected no frames, got %v %v", obs.states, obs.errs)
		}
	})

	t.Run("invalid json ignored", func(t *testing.T) {
		obs := &recordingObserver{}
		dispatchSessionFrame([]byte("not-json"), obs)
		dispatchSessionFrame([]byte(`{"status":"running"}`), obs)
		if len(obs.states) != 0 || len(obs.errs) != 0 {
			t.Fatalf("expected no frames, got %v %v", obs.states, obs.errs)
		}
	})
}

// TestAttachSessionWSFrames stands up a fake dashboard terminal endpoint and
// verifies frame handling both ways: replay binary + state/error frames are
// routed, the bearer token and mode are forwarded, and a normal close is
// reported.
func TestAttachSessionWSFrames(t *testing.T) {
	upgrader := websocket.Upgrader{}
	var gotAuth, gotRawQuery string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		gotRawQuery = r.URL.RawQuery
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		_ = conn.WriteMessage(websocket.TextMessage,
			[]byte(`{"type":"state","status":"running","pid":4242,"uptime_secs":120}`))
		_ = conn.WriteMessage(websocket.BinaryMessage, []byte("replay:hello\r\n"))
		_ = conn.WriteMessage(websocket.TextMessage,
			[]byte(`{"type":"error","code":"too_many_attachments","message":"limit 4"}`))
		time.Sleep(500 * time.Millisecond)
		_ = conn.WriteMessage(websocket.CloseMessage,
			websocket.FormatCloseMessage(websocket.CloseNormalClosure, ""))
	}))
	defer srv.Close()

	wsURL, err := sessionTerminalWSURL(srv.URL, "default", "sess-1", false)
	if err != nil {
		t.Fatal(err)
	}

	var stdout, stderr bytes.Buffer
	ttyFd := -1
	code, err := attachSessionWS(contextTimeout(t, 5*time.Second),
		wsURL, "tok-123", false, nil, &stdout, &stderr, ttyFd)
	if err != nil {
		t.Fatalf("attachSessionWS error: %v", err)
	}
	if code != websocket.CloseNormalClosure {
		t.Fatalf("expected normal close, got %d", code)
	}
	if gotAuth != "Bearer tok-123" {
		t.Fatalf("expected bearer token forwarded, got %q", gotAuth)
	}
	if gotRawQuery != "mode=ro" {
		t.Fatalf("expected mode=ro, got %q", gotRawQuery)
	}
	if got := stdout.String(); got != "replay:hello\r\n" {
		t.Fatalf("expected replay output on stdout, got %q", got)
	}
	if !strings.Contains(stderr.String(), "[state] running, pid 4242, uptime 120s") {
		t.Fatalf("expected state on stderr, got %q", stderr.String())
	}
	if !strings.Contains(stderr.String(), "[error] too_many_attachments: limit 4") {
		t.Fatalf("expected error frame on stderr, got %q", stderr.String())
	}
}

// TestAttachSessionWSReadWrite verifies that --rw forwards stdin keystrokes as
// binary frames to the server.
func TestAttachSessionWSReadWrite(t *testing.T) {
	upgrader := websocket.Upgrader{}
	var (
		mu    sync.Mutex
		input []byte
	)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		_ = conn.WriteMessage(websocket.BinaryMessage, []byte("ok\r\n"))
		// The client sends "ls\r" as three one-byte binary frames.
		for i := 0; i < 3; i++ {
			_, data, err := conn.ReadMessage()
			if err != nil {
				return
			}
			mu.Lock()
			input = append(input, data...)
			mu.Unlock()
		}
		_ = conn.WriteMessage(websocket.CloseMessage,
			websocket.FormatCloseMessage(websocket.CloseNormalClosure, ""))
	}))
	defer srv.Close()

	wsURL, err := sessionTerminalWSURL(srv.URL, "default", "sess-1", true)
	if err != nil {
		t.Fatal(err)
	}

	stdin := strings.NewReader("ls\r")
	var stdout, stderr bytes.Buffer
	code, err := attachSessionWS(contextTimeout(t, 5*time.Second),
		wsURL, "", true, stdin, &stdout, &stderr, -1)
	if err != nil {
		t.Fatalf("attachSessionWS error: %v", err)
	}
	if code != websocket.CloseNormalClosure {
		t.Fatalf("expected normal close, got %d", code)
	}

	mu.Lock()
	gotInput := string(input)
	mu.Unlock()
	if gotInput != "ls\r" {
		t.Fatalf("expected keystrokes forwarded as binary, got %q", gotInput)
	}
	if got := stdout.String(); got != "ok\r\n" {
		t.Fatalf("expected output on stdout, got %q", got)
	}
}

func TestAttachSessionWSRejectsPreUpgradeError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusConflict)
		_, _ = w.Write([]byte(`{"error":"Conflict","message":"writer_busy"}`))
	}))
	defer srv.Close()

	var stdout, stderr bytes.Buffer
	wsURL, uerr := sessionTerminalWSURL(srv.URL, "default", "sess-1", true)
	if uerr != nil {
		t.Fatalf("building ws url: %v", uerr)
	}
	_, err := attachSessionWS(contextTimeout(t, 5*time.Second),
		wsURL,
		"", true, nil, &stdout, &stderr, -1)
	if err == nil {
		t.Fatal("expected error for pre-upgrade 409")
	}
	if !strings.Contains(err.Error(), "409") || !strings.Contains(err.Error(), "writer_busy") {
		t.Fatalf("expected 409/writer_busy in error, got: %v", err)
	}
}

func TestStdoutSessionObserver(t *testing.T) {
	var out, errOut bytes.Buffer
	obs := &stdoutSessionObserver{out: &out, errOut: &errOut}

	obs.onBinaryOutput([]byte("hello"))
	pid := 42
	rc := 3
	u := int64(60)
	obs.onState(sessionStateFrame{Status: "restarting", PID: &pid, RestartCount: &rc, UptimeSecs: &u, LastExitReason: "exit status 1"})
	obs.onErrorFrame("not_running", "")

	if got := out.String(); got != "hello" {
		t.Fatalf("expected hello on out, got %q", got)
	}
	want := "[state] restarting, pid 42, restarts 3, uptime 60s, last exit: exit status 1\n"
	if got := errOut.String(); !strings.Contains(got, want) {
		t.Fatalf("expected %q in stderr, got %q", want, errOut.String())
	}
	if !strings.Contains(errOut.String(), "[error] not_running\n") {
		t.Fatalf("expected bare error code, got %q", errOut.String())
	}
}

func TestSessionResizeMessageJSON(t *testing.T) {
	msg := sessionResizeMessage{Type: "resize", Cols: 80, Rows: 24}
	var back sessionResizeMessage
	if err := json.Unmarshal(sessionJSON(msg), &back); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(back, msg) {
		t.Fatalf("round-trip mismatch: %+v vs %+v", back, msg)
	}
	if got := string(sessionJSON(map[string]string{"a": "b"})); got != `{"a":"b"}` {
		t.Fatalf("unexpected json: %s", got)
	}
}

// contextTimeout is a small helper so tests fail fast.
func contextTimeout(t *testing.T, d time.Duration) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), d)
	t.Cleanup(cancel)
	return ctx
}
