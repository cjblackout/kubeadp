// Copyright Contributors to the kubeadp project

package tracker

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	// VikunjaSignatureHeader carries the hex-encoded HMAC-SHA256 digest of the webhook body.
	VikunjaSignatureHeader = "X-Vikunja-Signature"

	defaultHTTPTimeout = 15 * time.Second
)

// Vikunja implements Tracker against the Vikunja REST API v1 and webhooks.
type Vikunja struct {
	baseURL       *url.URL
	webhookSecret []byte
	httpClient    *http.Client
}

// NewVikunja constructs a Vikunja client with request timeouts and cross-host redirect protection.
func NewVikunja(baseURL, webhookSecret string, timeout time.Duration) (*Vikunja, error) {
	parsed, err := url.Parse(strings.TrimRight(strings.TrimSpace(baseURL), "/"))
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return nil, fmt.Errorf("invalid vikunja base URL %q", baseURL)
	}
	if timeout <= 0 {
		timeout = defaultHTTPTimeout
	}
	v := &Vikunja{
		baseURL:       parsed,
		webhookSecret: []byte(webhookSecret),
	}
	v.httpClient = &http.Client{
		Timeout: timeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return fmt.Errorf("stopped after 5 redirects")
			}
			if !strings.EqualFold(req.URL.Host, parsed.Host) {
				return fmt.Errorf("refusing redirect to different host %q", req.URL.Host)
			}
			return nil
		},
	}
	return v, nil
}

// VerifyAndParseWebhook verifies X-Vikunja-Signature using HMAC-SHA256 and parses supported events.
func (v *Vikunja) VerifyAndParseWebhook(headers http.Header, body []byte) (*Event, error) {
	sigHeader := strings.TrimSpace(headers.Get(VikunjaSignatureHeader))
	if sigHeader == "" {
		return nil, ErrInvalidSignature
	}
	gotMAC, err := hex.DecodeString(sigHeader)
	if err != nil {
		return nil, ErrInvalidSignature
	}
	mac := hmac.New(sha256.New, v.webhookSecret)
	mac.Write(body)
	expectedMAC := mac.Sum(nil)
	if !hmac.Equal(gotMAC, expectedMAC) {
		return nil, ErrInvalidSignature
	}

	var payload vikunjaWebhookPayload
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, fmt.Errorf("decode webhook payload: %w", err)
	}
	switch EventKind(payload.EventName) {
	case EventTaskAssigned:
		taskID := formatVikunjaID(payload.Data.Task.ID)
		if taskID == "" {
			return nil, fmt.Errorf("webhook %s missing task id", payload.EventName)
		}
		return &Event{
			Kind:     EventTaskAssigned,
			TaskID:   taskID,
			Author:   strings.TrimSpace(payload.Data.Doer.Username),
			Assignee: strings.TrimSpace(payload.Data.Assignee.Username),
		}, nil
	case EventTaskCommented:
		taskID := formatVikunjaID(payload.Data.Task.ID)
		if taskID == "" {
			return nil, fmt.Errorf("webhook %s missing task id", payload.EventName)
		}
		commentID := formatVikunjaID(payload.Data.Comment.ID)
		if commentID == "" {
			return nil, fmt.Errorf("webhook %s missing comment id", payload.EventName)
		}
		author := strings.TrimSpace(payload.Data.Doer.Username)
		if author == "" {
			author = strings.TrimSpace(payload.Data.Comment.Author.Username)
		}
		return &Event{
			Kind:      EventTaskCommented,
			TaskID:    taskID,
			Author:    author,
			CommentID: commentID,
			Comment:   payload.Data.Comment.Comment,
		}, nil
	default:
		return nil, ErrUnknownEvent
	}
}

// GetTask retrieves a task by ID from Vikunja REST API v1.
func (v *Vikunja) GetTask(ctx context.Context, token, taskID string) (*Task, error) {
	path := fmt.Sprintf("/api/v1/tasks/%s", url.PathEscape(taskID))
	var resp vikunjaTask
	if err := v.doJSON(ctx, http.MethodGet, path, token, nil, &resp); err != nil {
		return nil, err
	}
	id := formatVikunjaID(resp.ID)
	if id == "" {
		id = taskID
	}
	taskURL := fmt.Sprintf("%s/tasks/%s", v.baseURL.String(), url.PathEscape(id))
	return &Task{
		ID:          id,
		Title:       resp.Title,
		Description: resp.Description,
		URL:         taskURL,
	}, nil
}

// AddComment posts a comment to the given task.
func (v *Vikunja) AddComment(ctx context.Context, token, taskID, body string) error {
	path := fmt.Sprintf("/api/v1/tasks/%s/comments", url.PathEscape(taskID))
	payload := map[string]string{"comment": body}
	return v.doJSON(ctx, http.MethodPut, path, token, payload, nil)
}

// SetLabel ensures label is attached to the task and removes any labels listed in removeLabels.
func (v *Vikunja) SetLabel(ctx context.Context, token, taskID, label string, removeLabels []string) error {
	label = strings.TrimSpace(label)
	if label == "" && len(removeLabels) == 0 {
		return nil
	}

	taskPath := fmt.Sprintf("/api/v1/tasks/%s", url.PathEscape(taskID))
	var task vikunjaTask
	if err := v.doJSON(ctx, http.MethodGet, taskPath, token, nil, &task); err != nil {
		return err
	}

	removeSet := make(map[string]struct{}, len(removeLabels))
	for _, r := range removeLabels {
		if r != "" && r != label {
			removeSet[r] = struct{}{}
		}
	}

	hasTarget := false
	for _, existing := range task.Labels {
		if existing.Title == label {
			hasTarget = true
			continue
		}
		if _, rm := removeSet[existing.Title]; rm {
			delPath := fmt.Sprintf("/api/v1/tasks/%s/labels/%d", url.PathEscape(taskID), existing.ID)
			if err := v.doJSON(ctx, http.MethodDelete, delPath, token, nil, nil); err != nil {
				return err
			}
		}
	}

	if label == "" || hasTarget {
		return nil
	}

	labelID, err := v.findOrCreateLabel(ctx, token, label)
	if err != nil {
		return err
	}
	putPath := fmt.Sprintf("/api/v1/tasks/%s/labels", url.PathEscape(taskID))
	return v.doJSON(ctx, http.MethodPut, putPath, token, map[string]int64{"label_id": labelID}, nil)
}

func (v *Vikunja) findOrCreateLabel(ctx context.Context, token, title string) (int64, error) {
	var labels []vikunjaLabel
	if err := v.doJSON(ctx, http.MethodGet, "/api/v1/labels?s="+url.QueryEscape(title), token, nil, &labels); err != nil {
		return 0, err
	}
	for _, l := range labels {
		if l.Title == title {
			return l.ID, nil
		}
	}
	var created vikunjaLabel
	if err := v.doJSON(ctx, http.MethodPut, "/api/v1/labels", token, map[string]string{"title": title}, &created); err != nil {
		return 0, err
	}
	if created.ID == 0 {
		return 0, fmt.Errorf("created label %q has empty id", title)
	}
	return created.ID, nil
}

func (v *Vikunja) doJSON(ctx context.Context, method, path, token string, reqBody any, out any) error {
	var bodyReader io.Reader
	if reqBody != nil {
		buf, err := json.Marshal(reqBody)
		if err != nil {
			return fmt.Errorf("marshal request: %w", err)
		}
		bodyReader = bytes.NewReader(buf)
	}
	endpoint := v.baseURL.String() + path
	req, err := http.NewRequestWithContext(ctx, method, endpoint, bodyReader)
	if err != nil {
		return fmt.Errorf("build request %s %s: %w", method, path, err)
	}
	if reqBody != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Accept", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}

	resp, err := v.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("tracker %s %s: %w", method, path, err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		snippet, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return &HTTPError{
			StatusCode: resp.StatusCode,
			Method:     method,
			Path:       path,
			Body:       strings.TrimSpace(string(snippet)),
		}
	}
	if out == nil {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
		return nil
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(out); err != nil {
		return fmt.Errorf("decode response %s %s: %w", method, path, err)
	}
	return nil
}

func formatVikunjaID(id int64) string {
	if id <= 0 {
		return ""
	}
	return strconv.FormatInt(id, 10)
}

type vikunjaWebhookPayload struct {
	EventName string `json:"event_name"`
	Data      struct {
		Task     vikunjaTask    `json:"task"`
		Doer     vikunjaUser    `json:"doer"`
		Assignee vikunjaUser    `json:"assignee"`
		Comment  vikunjaComment `json:"comment"`
	} `json:"data"`
}

type vikunjaUser struct {
	ID       int64  `json:"id"`
	Username string `json:"username"`
}

type vikunjaTask struct {
	ID          int64          `json:"id"`
	Title       string         `json:"title"`
	Description string         `json:"description"`
	Labels      []vikunjaLabel `json:"labels"`
}

type vikunjaLabel struct {
	ID    int64  `json:"id"`
	Title string `json:"title"`
}

type vikunjaComment struct {
	ID      int64       `json:"id"`
	Comment string      `json:"comment"`
	Author  vikunjaUser `json:"author"`
}
