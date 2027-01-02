// Copyright Contributors to the kubeadp project

package kubeadp

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
)

// Outcome values reported in ApplySessionResult.Applied.
const (
	SessionAppliedCreated   = "created"
	SessionAppliedReplaced  = "replaced"
	SessionAppliedUnchanged = "unchanged"
)

// Session represents a supervised orchestrator session returned by the worker.
type Session struct {
	Name             string                      `json:"name"`
	Status           string                      `json:"status"`
	PID              *int                        `json:"pid,omitempty"`
	StartTime        string                      `json:"start_time,omitempty"`
	StartTimeEpoch   int64                       `json:"start_time_epoch,omitempty"`
	UptimeSecs       float64                     `json:"uptime_secs,omitempty"`
	RestartCount     int                         `json:"restart_count,omitempty"`
	LastExitReason   string                      `json:"last_exit_reason,omitempty"`
	LastHealthResult string                      `json:"last_health_result,omitempty"`
	Paused           bool                        `json:"paused"`
	Controlled       bool                        `json:"controlled"`
	Engine           *string                     `json:"engine,omitempty"`
	EngineReady      *bool                       `json:"engine_ready,omitempty"`
	RemoteControl    *SessionRemoteControlStatus `json:"remote_control,omitempty"`
	ConfigHash       string                      `json:"config_hash,omitempty"`
	Source           string                      `json:"source,omitempty"`
	HindsightMemory  map[string]any              `json:"hindsight_memory,omitempty"`
	RepoNote         *string                     `json:"repo_note,omitempty"`
}

// SessionRemoteControlStatus reports the remote-control state of a session.
type SessionRemoteControlStatus struct {
	State   string  `json:"state"`
	Name    *string `json:"name,omitempty"`
	URL     *string `json:"url,omitempty"`
	Message *string `json:"message,omitempty"`
}

// SessionMessageResponse is returned by POST /api/v1/sessions/{name}/message.
type SessionMessageResponse struct {
	Session  string `json:"session"`
	Accepted bool   `json:"accepted"`
	Bytes    int    `json:"bytes"`
}

// ApplySessionResult is the response from PUT /api/v1/sessions/{name}.
type ApplySessionResult struct {
	Session
	ConfigHash string `json:"config_hash"`
	Applied    string `json:"applied"`
}

func sessionPath(name, suffix string) string {
	return "/api/v1/sessions/" + url.PathEscape(name) + suffix
}

// SessionsList returns all supervised sessions on the worker.
func (c *Client) SessionsList(ctx context.Context) ([]Session, error) {
	var resp struct {
		Sessions []Session `json:"sessions"`
	}
	if _, err := c.do(ctx, http.MethodGet, "/api/v1/sessions", nil, nil, &resp); err != nil {
		return nil, err
	}
	return resp.Sessions, nil
}

// SessionGet fetches the status of a single session.
func (c *Client) SessionGet(ctx context.Context, name string) (*Session, error) {
	return doJSON[Session](c, ctx, http.MethodGet, sessionPath(name, ""), nil, nil)
}

// SessionStart starts a stopped session.
func (c *Client) SessionStart(ctx context.Context, name string) (*Session, error) {
	return doJSON[Session](c, ctx, http.MethodPost, sessionPath(name, "/start"), nil, struct{}{})
}

// SessionStop stops a running session.
func (c *Client) SessionStop(ctx context.Context, name string) (*Session, error) {
	return doJSON[Session](c, ctx, http.MethodPost, sessionPath(name, "/stop"), nil, struct{}{})
}

// SessionRestart restarts a session.
func (c *Client) SessionRestart(ctx context.Context, name string) (*Session, error) {
	return doJSON[Session](c, ctx, http.MethodPost, sessionPath(name, "/restart"), nil, struct{}{})
}

// SessionLog fetches the tail of a session's log.
func (c *Client) SessionLog(ctx context.Context, name string, tail *uint64) (string, error) {
	q := url.Values{}
	if tail != nil {
		q.Set("tail", strconv.FormatUint(*tail, 10))
	}
	var resp struct {
		Session string `json:"session"`
		Log     string `json:"log"`
	}
	if _, err := c.do(ctx, http.MethodGet, sessionPath(name, "/log"), q, nil, &resp); err != nil {
		return "", err
	}
	return resp.Log, nil
}

// SessionFiles lists files inside a session's workspace.
func (c *Client) SessionFiles(ctx context.Context, name, pathFilter string, depth *uint32) ([]FileEntry, error) {
	return c.listFiles(ctx, sessionPath(name, "/files"), pathFilter, depth)
}

// SessionCat reads a file from a session's workspace.
func (c *Client) SessionCat(ctx context.Context, name, filePath, lines string, maxBytes *uint64) (string, error) {
	return c.readFile(ctx, sessionPath(name, "/cat"), filePath, lines, maxBytes)
}

// SessionMessage delivers a text message to a running session.
func (c *Client) SessionMessage(ctx context.Context, name, text string) (*SessionMessageResponse, error) {
	return doJSON[SessionMessageResponse](c, ctx, http.MethodPost, sessionPath(name, "/message"), nil, map[string]string{"text": text})
}

// ApplySession creates or updates a supervised session definition via PUT /api/v1/sessions/{name}.
func (c *Client) ApplySession(ctx context.Context, name string, session any) (*ApplySessionResult, error) {
	return doJSON[ApplySessionResult](c, ctx, http.MethodPut, sessionPath(name, ""), nil, session)
}

// DeleteSession removes a supervised session.
func (c *Client) DeleteSession(ctx context.Context, name string) error {
	return c.doVoid(ctx, http.MethodDelete, sessionPath(name, ""), nil, nil)
}
