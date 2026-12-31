// Copyright Contributors to the kubeadp project

package logging

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"runtime/debug"
	"strings"
	"sync"
	"syscall"

	"github.com/go-chi/chi/v5"
	"github.com/go-logr/logr"
)

// The HTTP helpers keep the state of a request's failure line in a small
// registry keyed by the response writer the middleware handed down. Handlers
// receive the middleware's response writer unchanged, so http.Flusher and
// http.Hijacker keep working for event streams and terminal WebSockets; the
// error writers (writeError and friends) find the request through the writer
// they already carry. The registry entry is removed when the request ends.

// requestState carries the per-request logging state of one response writer.
type requestState struct {
	req           *http.Request
	mu            sync.Mutex
	user          string
	failureLogged bool
}

func (s *requestState) setUser(user string) {
	s.mu.Lock()
	s.user = user
	s.mu.Unlock()
}

func (s *requestState) getUser() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.user
}

func (s *requestState) markFailureLogged() {
	s.mu.Lock()
	s.failureLogged = true
	s.mu.Unlock()
}

func (s *requestState) hasFailureLogged() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.failureLogged
}

// User is the authenticated caller, empty before or without authentication.
func (s *requestState) User() string { return s.getUser() }

// HasFailureLogged is the exported read of the failure-logged state, so the
// access middleware can decide whether the cause of a 5xx was recorded.
func (s *requestState) HasFailureLogged() bool { return s.hasFailureLogged() }

// writerRegistry maps a response writer to its request state for the lifetime
// of one request.
var writerRegistry sync.Map // map[http.ResponseWriter]*requestState

// WrapRequestResponse registers the state of one request on its response
// writer. Call it once per request, in the outermost logging middleware, and
// release it with ReleaseRequestResponse when the request ends.
func WrapRequestResponse(w http.ResponseWriter, r *http.Request) *requestState {
	s := &requestState{req: r}
	writerRegistry.Store(w, s)
	return s
}

// ReleaseRequestResponse removes the registration of a finished request.
func ReleaseRequestResponse(w http.ResponseWriter) {
	writerRegistry.Delete(w)
}

func stateFromWriter(w http.ResponseWriter) *requestState {
	if w == nil {
		return nil
	}
	if s, ok := writerRegistry.Load(w); ok {
		if state, ok := s.(*requestState); ok {
			return state
		}
	}
	return nil
}

// SetRequestUser records the authenticated user for the request. It is a
// no-op when the writer was not registered by the middleware (unit tests,
// direct answers).
func SetRequestUser(w http.ResponseWriter, user string) {
	if s := stateFromWriter(w); s != nil {
		s.setUser(user)
	}
}

// RequestFailureLogged reports whether a warn or error line was already
// written for this response, so the access middleware does not write a second
// one. Without a registered writer it reports false.
func RequestFailureLogged(w http.ResponseWriter) bool {
	if s := stateFromWriter(w); s != nil {
		return s.hasFailureLogged()
	}
	return false
}

// requestIDContextKey carries the request id through the context so outgoing
// calls (worker proxy) forward it in the X-Request-Id header.
type requestIDContextKey struct{}

// WithRequestID stores the request id in the context.
func WithRequestID(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, requestIDContextKey{}, id)
}

// RequestIDFromContext returns the stored request id, or "" when absent.
func RequestIDFromContext(ctx context.Context) string {
	if id, ok := ctx.Value(requestIDContextKey{}).(string); ok {
		return id
	}
	return ""
}

// sharePathPrefix is the path prefix of a share link. The credential of a
// share link is the token in its URL path, so the first segment after the
// prefix is redacted.
const sharePathPrefix = "/s/"

// SafePath returns a request path that is safe to write to the log. The
// token of a share link is redacted; every other path is returned verbatim.
// The raw query string is never part of the result.
func SafePath(path string) string {
	if !strings.HasPrefix(path, sharePathPrefix) {
		return path
	}
	rest := strings.TrimPrefix(path, sharePathPrefix)
	if i := strings.IndexByte(rest, '/'); i >= 0 {
		return sharePathPrefix + "[redacted]" + rest[i:]
	}
	return sharePathPrefix + "[redacted]"
}

// routeParamPattern matches a chi path parameter placeholder in a route
// pattern.
var routeParamPattern = regexp.MustCompile(`\{[a-zA-Z0-9_]+\}`)

// routeContext returns the chi routing context of the request, or nil when
// the request did not pass through the chi router.
func routeContext(r *http.Request) *chi.Context {
	if r == nil {
		return nil
	}
	if rctx, ok := r.Context().Value(chi.RouteCtxKey).(*chi.Context); ok {
		return rctx
	}
	return nil
}

// Route returns the chi route pattern of the request ("/namespaces/{namespace}/jobs/{name}").
// The pattern names the path parameters but never their values, so it is safe
// even for a share link's token route. Without a matched route (404 answers)
// it falls back to the redacted URL path.
func Route(r *http.Request) string {
	if r == nil {
		return ""
	}
	if rctx := routeContext(r); rctx != nil {
		if pattern := rctx.RoutePattern(); pattern != "" {
			return pattern
		}
	}
	return SafePath(r.URL.Path)
}

// RouteParams returns the path parameters of the matched route with their
// values, without the named redacted parameters (a share link's "token").
// Parameters whose value is empty are omitted.
func RouteParams(r *http.Request, redact ...string) map[string]string {
	rctx := routeContext(r)
	if rctx == nil {
		return nil
	}
	pattern := rctx.RoutePattern()
	if pattern == "" {
		return nil
	}
	skip := make(map[string]bool, len(redact))
	for _, name := range redact {
		skip[name] = true
	}
	params := map[string]string{}
	for _, m := range routeParamPattern.FindAllString(pattern, -1) {
		name := strings.Trim(m, "{}")
		if skip[name] {
			continue
		}
		if v := rctx.URLParam(name); v != "" {
			params[name] = v
		}
	}
	if len(params) == 0 {
		return nil
	}
	return params
}

// requestLogger builds the component logger for one request: component "http"
// with the method, the route pattern, the request id and the user.
func requestLogger(s *requestState) logr.Logger {
	l := Base().WithName("http")
	if s == nil || s.req == nil {
		return l
	}
	r := s.req
	kv := []any{
		"method", r.Method,
		"route", Route(r),
	}
	if id := RequestIDFromContext(r.Context()); id != "" {
		kv = append(kv, "requestId", id)
	}
	if user := s.getUser(); user != "" {
		kv = append(kv, "user", user)
	}
	return l.WithValues(kv...)
}

// RequestLogger returns the request-scoped component logger for a registered
// response writer.
func RequestLogger(w http.ResponseWriter) logr.Logger {
	return requestLogger(stateFromWriter(w))
}

// requestLoggerFor builds the component logger directly from a request, for
// helpers that hold the request but no registered writer.
func requestLoggerFor(r *http.Request) logr.Logger {
	l := Base().WithName("http")
	if r == nil {
		return l
	}
	kv := []any{
		"method", r.Method,
		"route", Route(r),
	}
	if id := RequestIDFromContext(r.Context()); id != "" {
		kv = append(kv, "requestId", id)
	}
	return l.WithValues(kv...)
}

// RequestLog emits one line with the request fields from the request itself.
// Use it for debug and info lines; warn and error lines go through RequestFail
// so the repetition control applies.
func RequestLog(r *http.Request, level Level, msg string, err error, fields ...Field) {
	emit(requestLoggerFor(r), level, msg, err, flatten(fields))
}

// RequestFail emits a warn or error line with the request fields and the
// repetition control; the key must identify the failing operation, typically
// the route and the status.
func RequestFail(r *http.Request, level Level, key, msg string, err error, fields ...Field) {
	Fail(requestLoggerFor(r), level, key, msg, err, fields...)
}

// requestFailureLevel maps an answered status to the level and the action of
// the line, per the logging rules: 5xx is an error the server gave up on, 4xx
// is info (the caller's problem), conflicts and aborted requests are debug, a
// rate limit is a warn worth retrying.
func requestFailureLevel(status int) (Level, string) {
	switch {
	case status >= 500:
		return LevelError, "gave-up"
	case status == http.StatusConflict:
		return LevelDebug, "ignored"
	case status == http.StatusTooManyRequests:
		return LevelWarn, "retry"
	case status >= 400:
		return LevelInfo, "ignored"
	default:
		return LevelDebug, ""
	}
}

// failureFields builds the status and action fields of a failure line.
func failureFields(status int, action string) []Field {
	fields := []Field{Int("status", status)}
	if action != "" {
		fields = append(fields, Action(action))
	}
	return fields
}

// LogRequestFailure writes the failure line for an answered error response.
// title is the fixed operation text, cause the reason the caller received.
// Without a registered writer it logs nothing, so unit tests stay silent.
func LogRequestFailure(w http.ResponseWriter, status int, title, cause string) {
	s := stateFromWriter(w)
	if s == nil {
		return
	}
	level, action := requestFailureLevel(status)
	if level == LevelDebug && status < 400 {
		return
	}
	if level == LevelError {
		s.markFailureLogged()
	}
	var err error
	if cause != "" {
		err = causeError(maskSecrets(truncate(cause, maxErrorBytes)))
	}
	emit(requestLogger(s), level, title, err, flatten(failureFields(status, action)))
}

// LogRequestFailureErr is LogRequestFailure with the original error, so the
// line carries the complete cause chain. A caller abandoning the request
// (context canceled) is logged at debug as ignored, not as a server failure.
func LogRequestFailureErr(w http.ResponseWriter, status int, title string, err error) {
	s := stateFromWriter(w)
	if s == nil {
		return
	}
	level, action := requestFailureLevel(status)
	if err != nil && errors.Is(err, context.Canceled) {
		level, action = LevelDebug, "ignored"
	}
	if level == LevelDebug && status < 400 {
		return
	}
	if level == LevelError {
		s.markFailureLogged()
	}
	emit(requestLogger(s), level, title, err, flatten(failureFields(status, action)))
}

// errorResponse is the JSON body of an error the middleware writes itself.
// It matches the server's ErrorResponse shape.
type errorResponse struct {
	Error   string `json:"error"`
	Message string `json:"message"`
	Code    int    `json:"code"`
}

// statusAwareWriter is the optional Status probe of a wrapped response
// writer; chi's WrapResponseWriter provides it.
type statusAwareWriter interface {
	Status() int
}

// writeInternalError answers 500 with the JSON error shape the handlers use.
// A connection that was hijacked (terminal WebSocket) must not be written:
// the write panic is swallowed, nothing reaches the hijacked connection.
func writeInternalError(w http.ResponseWriter) {
	defer func() { _ = recover() }()
	if sw, ok := w.(statusAwareWriter); ok && sw.Status() != 0 {
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusInternalServerError)
	_ = json.NewEncoder(w).Encode(errorResponse{
		Error:   "InternalError",
		Message: "internal server error",
		Code:    http.StatusInternalServerError,
	})
}

// clientGoneError reports whether a panic (or error) means the client went
// away: the request was canceled, the pipe is broken or the connection was
// reset. Such a request is not a server failure.
func clientGoneError(rec any) bool {
	switch v := rec.(type) {
	case error:
		if errors.Is(v, context.Canceled) ||
			errors.Is(v, syscall.EPIPE) ||
			errors.Is(v, syscall.ECONNRESET) {
			return true
		}
		return strings.Contains(v.Error(), "broken pipe") ||
			strings.Contains(v.Error(), "connection reset by peer")
	case string:
		return strings.Contains(v, "broken pipe") ||
			strings.Contains(v, "connection reset by peer")
	}
	return false
}

// Recoverer is the panic middleware: it answers 500 with the JSON error shape
// the handlers use and writes one JSON error line with the stack in a field.
// http.ErrAbortHandler is re-panicked for net/http to handle, a client that
// went away is not counted as an error, and a hijacked connection is never
// written to.
func Recoverer(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			rec := recover()
			if rec == nil {
				return
			}
			if rec == http.ErrAbortHandler {
				panic(rec)
			}
			if clientGoneError(rec) {
				emit(requestLoggerFor(r), LevelDebug,
					"request aborted by the client", PanicError(rec),
					flatten([]Field{Action("ignored")}))
				return
			}
			if s := stateFromWriter(w); s != nil {
				s.markFailureLogged()
			}
			writeInternalError(w)
			emit(requestLoggerFor(r), LevelError,
				"panic while serving the request", PanicError(rec),
				flatten([]Field{Stack(string(debug.Stack())), Action("gave-up"), Int("status", http.StatusInternalServerError)}))
		}()
		next.ServeHTTP(w, r)
	})
}
