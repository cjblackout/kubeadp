// Copyright Contributors to the kubeadp project

// Package logging provides the structured logging helpers every component
// uses. Every warn and error line carries the same fields: the cause chain of
// the error, the object the line is about (kind, namespace, name), the
// consequence for the operation (action, attempt, nextRetry) and, where an
// administrator can fix the problem, a hint. The level is chosen by the
// caller, never derived from the wording of the message.
//
// Levels: error means something is lost or a person is needed, warn means the
// operation is degraded or retried, info means a change of state, debug means
// detail. The repetition control keeps one failure from flooding the log: the
// first line is written at once, then at most one line per interval with the
// suppressed count, and one closing line when the failure ends.
//
// Nothing here may log a token, a credential, a prompt, a message of a user
// or an agent, or terminal content; ErrorValue masks credential-looking text
// before a cause reaches the log.
package logging

import (
	"fmt"
	"regexp"
	"sync/atomic"
	"time"

	"github.com/go-logr/logr"
)

// Level selects the severity of a line.
type Level int

const (
	// LevelDebug marks detail lines (logr V(1), printed as "debug").
	LevelDebug Level = 1
	// LevelInfo marks a change of state (logr info).
	LevelInfo Level = 0
	// LevelWarn marks a degraded or retried operation. logr has no warn
	// level; the zapr backend maps logr level -1 to the zap warn level, so
	// the line is printed as "warn".
	LevelWarn Level = -1
	// LevelError marks something lost or needing a person (logr error).
	LevelError Level = 2
)

// maxErrorBytes bounds the error field: the complete cause chain up to 4 KiB.
const maxErrorBytes = 4 * 1024

// maxStackBytes bounds a panic stack trace written to a log field.
const maxStackBytes = 8 * 1024

// Field is one structured key/value pair of a log line. Use the constructors
// below instead of building one by hand, so every line uses the same keys.
type Field struct {
	Key   string
	Value any
}

// Object names the Kubernetes object the line is about. Empty parts are
// omitted from the line.
func Object(kind, namespace, name string) Field {
	return Field{Key: "object", Value: objectRef{kind, namespace, name}}
}

type objectRef struct {
	kind      string
	namespace string
	name      string
}

func (o objectRef) fields() []any {
	var kv []any
	if o.kind != "" {
		kv = append(kv, "objectKind", o.kind)
	}
	if o.namespace != "" {
		kv = append(kv, "namespace", o.namespace)
	}
	if o.name != "" {
		kv = append(kv, "objectName", o.name)
	}
	return kv
}

// Action records the consequence for the operation: retry, gave-up, degraded
// or ignored.
func Action(action string) Field {
	return Str("action", action)
}

// Attempt records the retry attempt number (1-based). Zero omits the field.
func Attempt(n int) Field {
	return Int("attempt", n)
}

// NextRetry records when the next attempt happens. Zero omits the field.
func NextRetry(d time.Duration) Field {
	return Field{Key: "nextRetry", Value: d.String()}
}

// Hint carries one sentence an administrator can act on.
func Hint(text string) Field {
	return Str("hint", text)
}

// Target describes a call to another component: its host and the answer's
// status. A status of 0 omits the field (transport failure).
func Target(host string, status int) Field {
	return Field{Key: "target", Value: targetRef{host: host, status: status}}
}

type targetRef struct {
	host   string
	status int
}

func (t targetRef) fields() []any {
	kv := []any{"target", t.host}
	if t.status != 0 {
		kv = append(kv, "targetStatus", t.status)
	}
	return kv
}

// Str adds a string field.
func Str(key, value string) Field {
	return Field{Key: key, Value: value}
}

// Int adds an integer field. Zero omits the field; use Bool or Raw for a
// meaningful zero.
func Int(key string, n int) Field {
	return Field{Key: key, Value: n}
}

// Duration adds a duration field rendered as a Go duration string.
func Duration(key string, d time.Duration) Field {
	return Field{Key: key, Value: d.String()}
}

// Bool adds a boolean field.
func Bool(key string, value bool) Field {
	return Field{Key: key, Value: value}
}

// Raw adds a field with any value; use it sparingly so lines stay parseable.
func Raw(key string, value any) Field {
	return Field{Key: key, Value: value}
}

// Stack adds a truncated panic stack trace as a field.
func Stack(stack string) Field {
	return Str("stack", truncate(maskSecrets(stack), maxStackBytes))
}

// flatten turns fields into the key/value list logr accepts. Composite values
// (object, target) are expanded into their scalar keys so every line keeps
// stable, flat keys.
func flatten(fields []Field) []any {
	var kv []any
	for _, f := range fields {
		switch v := f.Value.(type) {
		case objectRef:
			kv = append(kv, v.fields()...)
		case targetRef:
			kv = append(kv, v.fields()...)
		default:
			kv = append(kv, f.Key, f.Value)
		}
	}
	return kv
}

// Log emits one line at the given level with the cause of err (nil omits the
// error field) and the given fields. Use Fail for warn and error lines so the
// repetition control applies.
func Log(logger logr.Logger, level Level, msg string, err error, fields ...Field) {
	emit(logger, level, msg, err, flatten(fields))
}

// emit writes the line through logr. kv must already be flat (see flatten);
// the repetition control stores flat kv.
func emit(logger logr.Logger, level Level, msg string, err error, kv []any) {
	// The cause travels with every line, masked and cut once, under the key
	// the zap error field uses: a warning without its cause cannot be acted
	// on, and an error must never carry an unmasked secret.
	if err != nil && level != LevelError {
		kv = append(kv, "error", ErrorValue(err))
	}
	switch level {
	case LevelError:
		if err != nil {
			err = causeError(ErrorValue(err))
		}
		logger.Error(err, msg, kv...)
	case LevelWarn:
		// logr clamps negative V levels to 0, so the warn level reaches
		// the backend through the sink: zapr maps the logr level -1 to
		// the zap warn level. The sink carries the logger's name and
		// fields.
		if sink := logger.GetSink(); sink != nil && sink.Enabled(int(LevelWarn)) {
			sink.Info(int(LevelWarn), msg, kv...)
		}
	case LevelDebug:
		logger.V(1).Info(msg, kv...)
	default:
		logger.Info(msg, kv...)
	}
}

// Fail logs a warn or error line with the repetition control: the first line
// for a key is written at once, further reports count silently, at most one
// line per rate interval carries the suppressed count, and one closing line
// is written when the failure ends. An empty key means no repetition control
// and behaves like Log. The key must identify the failing operation, not the
// moment: include the object identity, never a timestamp or a counter.
func Fail(logger logr.Logger, level Level, key, msg string, err error, fields ...Field) {
	if key == "" || level == LevelDebug || level == LevelInfo {
		emit(logger, level, msg, err, flatten(fields))
		return
	}
	cause := ""
	if err != nil {
		cause = ErrorValue(err)
	}
	kv := flatten(fields)
	rateReport(logger, level, key, msg, cause, kv)
}

// Grouped emits one line per change of cause, not one per call, at any level.
// It is the companion of Fail for cases where the caller wants repetition
// control at info too (a 4xx refusal repeats as often as the caller retries),
// while Fail keeps its contract that warn and error are the repetition
// controlled levels.
func Grouped(logger logr.Logger, level Level, key, msg string, err error, fields ...Field) {
	if key == "" || level == LevelDebug {
		emit(logger, level, msg, err, flatten(fields))
		return
	}
	cause := ""
	if err != nil {
		cause = ErrorValue(err)
	}
	kv := flatten(fields)
	rateReport(logger, level, key, msg, cause, kv)
}

// base holds the root logger the request-scoped helpers build on. The server
// installs its JSON logger at startup; tests install a capture sink.
var base atomic.Value

// SetBase installs the root logger for request-scoped helpers.
func SetBase(logger logr.Logger) {
	base.Store(logger)
}

// Base returns the root logger for request-scoped helpers, or a discard
// logger when none was installed.
func Base() logr.Logger {
	if l, ok := base.Load().(logr.Logger); ok {
		return l
	}
	return logr.Discard()
}

// ErrorValue renders an error chain for the error field: the complete chain,
// credential-looking text masked, up to 4 KiB. The JSON encoder escapes line
// breaks inside the field value.
func ErrorValue(err error) string {
	if err == nil {
		return ""
	}
	return truncate(maskSecrets(err.Error()), maxErrorBytes)
}

// truncate cuts a string at the limit and marks the cut. The cut point moves
// back past any multi-byte rune so the result stays valid UTF-8.
func truncate(s string, limit int) string {
	if len(s) <= limit {
		return s
	}
	cut := limit
	for cut > 0 && (s[cut]&0xC0) == 0x80 {
		cut--
	}
	return s[:cut] + " ...[truncated]"
}

// secretKeyPattern matches "password: value", "token=value" and friends so a
// cause that repeats a credential does not repeat it into the log. Values in
// double quotes are masked including the quotes. The authorization header has
// its own patterns (bearer, basic) because the scheme word would otherwise be
// eaten as the value.
var secretKeyPattern = regexp.MustCompile(`(?i)\b(password|passwd|token|secret|api[-_]?key|credentials?)\b(\s*[:=]\s*)("[^"]*"|[^\s,;}&'"]+)`)

// bearerPattern matches an Authorization bearer value.
var bearerPattern = regexp.MustCompile(`(?i)\bbearer\s+[A-Za-z0-9._~+/=-]+`)

// basicAuthPattern matches an Authorization basic value.
var basicAuthPattern = regexp.MustCompile(`(?i)\bbasic\s+[A-Za-z0-9+/=]{8,}`)

// jwtPattern matches a JSON web token: three base64url parts.
var jwtPattern = regexp.MustCompile(`\beyJ[A-Za-z0-9_-]+\.?[A-Za-z0-9_-]*\.?[A-Za-z0-9_-]*\b`)

// gitHubTokenPattern matches GitHub, GitLab, AWS access key, and age secret key formats.
var gitHubTokenPattern = regexp.MustCompile(`\b(?:gh[posur]_[A-Za-z0-9]{16,}|github_pat_[A-Za-z0-9_]{16,}|glpat-[A-Za-z0-9_-]{16,}|AKIA[A-Z0-9]{16}|AGE-SECRET-KEY-[A-Za-z0-9]+)\b`)

// skKeyPattern matches API keys of the sk-... shape.
var skKeyPattern = regexp.MustCompile(`\bsk-[A-Za-z0-9_-]{16,}\b`)

// jsonSecretPattern matches a JSON object member that carries a credential:
// "token": "abc" (the value may contain escaped characters).
var jsonSecretPattern = regexp.MustCompile(`(?i)"(password|passwd|token|secret|api[-_]?key|authorization|credentials?|access[-_]?token|refresh[-_]?token|client[-_]?secret|session[_-]?token)"\s*:\s*"(?:[^"\\]|\\.)*"`)

// jsonEscapedSecretPattern matches the same member inside a JSON string, where
// the quotes are escaped: \"token\":\"abc\".
var jsonEscapedSecretPattern = regexp.MustCompile(`(?i)\\"(password|passwd|token|secret|api[-_]?key|authorization|credentials?|access[-_]?token|refresh[-_]?token|client[-_]?secret|session[_-]?token)\\"\s*:\s*\\"(?:[^"\\]|\\.)*?\\"`)

// querySecretPattern matches a credential in a query string.
var querySecretPattern = regexp.MustCompile(`(?i)([?&])(access[_-]?token|auth[_-]?token|code|state|client[_-]?secret|refresh[_-]?token|session[_-]?token|password|secret|api[_-]?key|jwt|sig(?:nature)?)=[^&\s"']+`)

// pemPattern matches a PEM block, and a BEGIN line without its END (the
// remainder of the cause is then part of the key).
var pemPattern = regexp.MustCompile(`(?s)-----BEGIN [A-Z0-9 ]+-----.*?(?:-----END [A-Z0-9 ]+-----|$)`)

// urlCredentialPattern matches user:password@ inside a URL.
var urlCredentialPattern = regexp.MustCompile(`://([^/\s:@]+):([^@\s/]+)@`)

// maskSecrets replaces credential-looking text with [redacted]. It is the
// last line of defence for cause chains; call sites must still never pass a
// secret as a field value.
func maskSecrets(s string) string {
	if s == "" {
		return s
	}
	s = pemPattern.ReplaceAllString(s, "-----BEGIN [redacted]")
	s = secretKeyPattern.ReplaceAllString(s, "${1}${2}[redacted]")
	s = bearerPattern.ReplaceAllString(s, "Bearer [redacted]")
	s = basicAuthPattern.ReplaceAllString(s, "Basic [redacted]")
	s = gitHubTokenPattern.ReplaceAllString(s, "[redacted]")
	s = skKeyPattern.ReplaceAllString(s, "[redacted]")
	s = jwtPattern.ReplaceAllString(s, "[redacted]")
	s = jsonSecretPattern.ReplaceAllString(s, `"$1":"[redacted]"`)
	s = jsonEscapedSecretPattern.ReplaceAllString(s, `\"$1\":\"[redacted]\"`)
	s = querySecretPattern.ReplaceAllString(s, "${1}$2=[redacted]")
	s = urlCredentialPattern.ReplaceAllString(s, "://$1:[redacted]@")
	return s
}

// PanicError wraps a recovered panic value so a panic line carries a cause.
func PanicError(rec any) error {
	return fmt.Errorf("panic: %v", rec)
}

// causeString is an error whose message is already rendered: the repetition
// control stores masked cause strings and rebuilds the error for the line.
type causeString string

func (c causeString) Error() string { return string(c) }

func causeError(s string) error { return causeString(s) }
