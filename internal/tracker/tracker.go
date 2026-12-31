// Copyright Contributors to the kubeadp project

// Package tracker bridges external task trackers (currently Vikunja) and
// kubeadp Jobs.
package tracker

import (
	"context"
	"errors"
	"fmt"
	"net/http"
)

const (
	// MaxWebhookBodyBytes is the maximum accepted webhook payload size (1 MiB).
	MaxWebhookBodyBytes = 1 << 20
	// MaxReportBytes is the maximum size of a finished job's final report comment (4 KiB).
	MaxReportBytes = 4096
	// MaxActionRequests is the maximum number of entries allowed in Job.spec.actionRequests.
	MaxActionRequests = 100
	// AnnotationActionLimitNotified marks a Job whose task was already notified that no more comments fit.
	AnnotationActionLimitNotified = "kubeadp.io/tracker-action-limit-notified"
)

var (
	// ErrInvalidSignature is returned when a webhook signature is missing or invalid.
	ErrInvalidSignature = errors.New("invalid webhook signature")
	// ErrUnknownEvent is returned when a webhook event name is not handled.
	ErrUnknownEvent = errors.New("unknown webhook event")
)

// HTTPError represents a non-2xx HTTP response returned by a tracker backend.
type HTTPError struct {
	StatusCode int
	Method     string
	Path       string
	Body       string
}

func (e *HTTPError) Error() string {
	return fmt.Sprintf("tracker %s %s returned %d: %s", e.Method, e.Path, e.StatusCode, e.Body)
}

// IsHTTPStatus reports whether err wraps an *HTTPError with the given status code.
func IsHTTPStatus(err error, statusCode int) bool {
	var httpErr *HTTPError
	return errors.As(err, &httpErr) && httpErr.StatusCode == statusCode
}

// EventKind identifies a normalized tracker webhook event.
type EventKind string

const (
	// EventTaskAssigned indicates a task was assigned to a user.
	EventTaskAssigned EventKind = "task.assignee.created"
	// EventTaskCommented indicates a comment was added to a task.
	EventTaskCommented EventKind = "task.comment.created"
)

// Task is the normalized view of a task in an external tracker.
type Task struct {
	ID          string
	Title       string
	Description string
	URL         string
}

// Event is a normalized incoming webhook event from a task tracker.
type Event struct {
	Kind      EventKind
	TaskID    string
	Author    string
	Assignee  string
	CommentID string
	Comment   string
}

// Tracker defines the interface implemented by external task tracker backends.
type Tracker interface {
	// GetTask fetches task details using the given bearer token.
	GetTask(ctx context.Context, token, taskID string) (*Task, error)
	// AddComment posts a comment on the task using the given bearer token.
	AddComment(ctx context.Context, token, taskID, body string) error
	// SetLabel applies label to the task and removes any of removeLabels present.
	SetLabel(ctx context.Context, token, taskID, label string, removeLabels []string) error
	// VerifyAndParseWebhook validates the webhook signature and decodes the event.
	VerifyAndParseWebhook(headers http.Header, body []byte) (*Event, error)
}
