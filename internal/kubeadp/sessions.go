package kubeadp

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
)

const (
	SessionAppliedCreated   = "created"
	SessionAppliedReplaced  = "replaced"
	SessionAppliedUnchanged = "unchanged"
)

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

type SessionRemoteControlStatus struct {
	State   string  `json:"state"`
	Name    *string `json:"name,omitempty"`
	URL     *string `json:"url,omitempty"`
	Message *string `json:"message,omitempty"`
}

type SessionMessageResponse struct {
	Session  string `json:"session"`
	Accepted bool   `json:"accepted"`
	Bytes    int    `json:"bytes"`
}

type ApplySessionResult struct {
	Session
	ConfigHash string `json:"config_hash"`
	Applied    string `json:"applied"`
}

func sessionPath(name, suffix string) string {
	return "/api/v1/sessions/" + url.PathEscape(name) + suffix
}

func (c *Client) SessionsList(ctx context.Context) ([]Session, error) {
	var resp struct {
		Sessions []Session `json:"sessions"`
	}
	if _, err := c.do(ctx, http.MethodGet, "/api/v1/sessions", nil, nil, &resp); err != nil {
		return nil, err
	}
	return resp.Sessions, nil
}

func (c *Client) SessionGet(ctx context.Context, name string) (*Session, error) {
	return doJSON[Session](c, ctx, http.MethodGet, sessionPath(name, ""), nil, nil)
}

func (c *Client) SessionStart(ctx context.Context, name string) (*Session, error) {
	return doJSON[Session](c, ctx, http.MethodPost, sessionPath(name, "/start"), nil, struct{}{})
}

func (c *Client) SessionStop(ctx context.Context, name string) (*Session, error) {
	return doJSON[Session](c, ctx, http.MethodPost, sessionPath(name, "/stop"), nil, struct{}{})
}

func (c *Client) SessionRestart(ctx context.Context, name string) (*Session, error) {
	return doJSON[Session](c, ctx, http.MethodPost, sessionPath(name, "/restart"), nil, struct{}{})
}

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

func (c *Client) SessionFiles(ctx context.Context, name, pathFilter string, depth *uint32) ([]FileEntry, error) {
	return c.listFiles(ctx, sessionPath(name, "/files"), pathFilter, depth)
}

func (c *Client) SessionCat(ctx context.Context, name, filePath, lines string, maxBytes *uint64) (string, error) {
	return c.readFile(ctx, sessionPath(name, "/cat"), filePath, lines, maxBytes)
}

func (c *Client) SessionMessage(ctx context.Context, name, text string) (*SessionMessageResponse, error) {
	return doJSON[SessionMessageResponse](c, ctx, http.MethodPost, sessionPath(name, "/message"), nil, map[string]string{"text": text})
}

func (c *Client) ApplySession(ctx context.Context, name string, session any) (*ApplySessionResult, error) {
	return doJSON[ApplySessionResult](c, ctx, http.MethodPut, sessionPath(name, ""), nil, session)
}

func (c *Client) DeleteSession(ctx context.Context, name string) error {
	return c.doVoid(ctx, http.MethodDelete, sessionPath(name, ""), nil, nil)
}
