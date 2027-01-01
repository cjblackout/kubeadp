// Copyright Contributors to the kubeadp project

package handlers

import (
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
)

// actionDef describes one job action: its JobActionRequest type, the status
// string answered on success, and an optional decoder that reads and validates
// the request body and builds the action request. A nil decoder accepts no body.
type actionDef struct {
	typ   string
	resp  string
	build func(w http.ResponseWriter, r *http.Request) (kubeadpv1alpha1.JobActionRequest, string, bool)
}

// statResp returns the response status string for an action, using the
// definition's default unless the build function overrode it.
func (d actionDef) statResp(over string) string {
	if over != "" {
		return over
	}
	return d.resp
}

// jobActions is the single table of run actions: name -> definition. Every
// action appends a JobActionRequest through appendActionRequest and answers
// with its status string; the handful that read a body get a build closure.
var jobActions = map[string]actionDef{
	"retry":     {typ: "retry", resp: "retried", build: buildRetry},
	"kill":      {typ: "kill", resp: "killed"},
	"commit":    {typ: "commit", resp: "committed", build: buildCommit},
	"discard":   {typ: "discard", resp: "discarded", build: buildDiscard},
	"clean":     {typ: "clean", resp: "cleaned", build: buildClean},
	"review":    {typ: "review", resp: "reviewed", build: buildReview},
	"message":   {typ: "message", resp: "sent", build: buildMessage},
	"interrupt": {typ: "interrupt", resp: "interrupted"},
	"pause":     {typ: "pause", resp: "paused", build: buildPause},
	"compact":   {typ: "compact", resp: "compacted"},
	"fork":      {typ: "fork", resp: "fork requested", build: buildFork},
	"revert":    {typ: "revert", resp: "reverted", build: buildRevert},
	"resume":    {typ: "resume", resp: "resumed", build: buildResume},
	"unrevert":  {typ: "unrevert", resp: "unreverted"},
}

// runAction executes the named job action: decode the body (if any), append the
// action request to the Job, and answer with the controller's result.
func (h *JobActionHandler) runAction(w http.ResponseWriter, r *http.Request, name string) {
	namespace := chi.URLParam(r, "namespace")
	jobName := chi.URLParam(r, "name")

	def := jobActions[name]
	var req kubeadpv1alpha1.JobActionRequest
	var over string
	if def.build != nil {
		var ok bool
		req, over, ok = def.build(w, r)
		if !ok {
			return
		}
	}
	if req.Type == "" {
		req.Type = def.typ
	}
	h.appendActionRequest(w, r, namespace, jobName, req, def.statResp(over))
}

// Each retry handles POST .../jobs/{name}/<action> by decoding its optional body
// and wrapping it in the corresponding JobActionRequest.

func (h *JobActionHandler) Retry(w http.ResponseWriter, r *http.Request) { h.runAction(w, r, "retry") }
func (h *JobActionHandler) Kill(w http.ResponseWriter, r *http.Request)  { h.runAction(w, r, "kill") }
func (h *JobActionHandler) Commit(w http.ResponseWriter, r *http.Request) {
	h.runAction(w, r, "commit")
}
func (h *JobActionHandler) Discard(w http.ResponseWriter, r *http.Request) {
	h.runAction(w, r, "discard")
}
func (h *JobActionHandler) Clean(w http.ResponseWriter, r *http.Request) { h.runAction(w, r, "clean") }
func (h *JobActionHandler) Review(w http.ResponseWriter, r *http.Request) {
	h.runAction(w, r, "review")
}
func (h *JobActionHandler) Message(w http.ResponseWriter, r *http.Request) {
	h.runAction(w, r, "message")
}
func (h *JobActionHandler) Interrupt(w http.ResponseWriter, r *http.Request) {
	h.runAction(w, r, "interrupt")
}
func (h *JobActionHandler) Pause(w http.ResponseWriter, r *http.Request) { h.runAction(w, r, "pause") }
func (h *JobActionHandler) Compact(w http.ResponseWriter, r *http.Request) {
	h.runAction(w, r, "compact")
}
func (h *JobActionHandler) Fork(w http.ResponseWriter, r *http.Request) { h.runAction(w, r, "fork") }
func (h *JobActionHandler) Revert(w http.ResponseWriter, r *http.Request) {
	h.runAction(w, r, "revert")
}
func (h *JobActionHandler) Resume(w http.ResponseWriter, r *http.Request) {
	h.runAction(w, r, "resume")
}
func (h *JobActionHandler) Unrevert(w http.ResponseWriter, r *http.Request) {
	h.runAction(w, r, "unrevert")
}

func buildRetry(w http.ResponseWriter, r *http.Request) (kubeadpv1alpha1.JobActionRequest, string, bool) {
	var req struct {
		Prompt         string `json:"prompt"`
		Model          string `json:"model"`
		Hindsight      string `json:"hindsight"`
		HindsightQuery string `json:"hindsight_query"`
		TurnSync       *bool  `json:"hindsight_turn_sync"`
		Compact        *bool  `json:"compact"`
	}
	if !decodeOptionalJSON(w, r, &req) {
		return kubeadpv1alpha1.JobActionRequest{}, "", false
	}
	return kubeadpv1alpha1.JobActionRequest{
		Prompt: req.Prompt, Model: req.Model, Hindsight: req.Hindsight,
		HindsightQuery: req.HindsightQuery, HindsightTurnSync: req.TurnSync, Compact: req.Compact,
	}, "", true
}

func buildCommit(w http.ResponseWriter, r *http.Request) (kubeadpv1alpha1.JobActionRequest, string, bool) {
	var req struct {
		Message string   `json:"message"`
		Only    []string `json:"only"`
		Exclude []string `json:"exclude"`
	}
	if !decodeOptionalJSON(w, r, &req) {
		return kubeadpv1alpha1.JobActionRequest{}, "", false
	}
	return kubeadpv1alpha1.JobActionRequest{Prompt: req.Message, Only: req.Only, Exclude: req.Exclude}, "", true
}

func buildDiscard(w http.ResponseWriter, r *http.Request) (kubeadpv1alpha1.JobActionRequest, string, bool) {
	var req struct {
		Files []string `json:"files"`
	}
	if !decodeOptionalJSON(w, r, &req) {
		return kubeadpv1alpha1.JobActionRequest{}, "", false
	}
	if len(req.Files) == 0 {
		writeError(w, http.StatusBadRequest, "BadRequest", "files is required: the untracked files to delete")
		return kubeadpv1alpha1.JobActionRequest{}, "", false
	}
	return kubeadpv1alpha1.JobActionRequest{Files: req.Files}, "", true
}

func buildClean(w http.ResponseWriter, r *http.Request) (kubeadpv1alpha1.JobActionRequest, string, bool) {
	var req struct {
		Force    bool `json:"force"`
		PurgeLog bool `json:"purge_log"`
	}
	if !decodeOptionalJSON(w, r, &req) {
		return kubeadpv1alpha1.JobActionRequest{}, "", false
	}
	return kubeadpv1alpha1.JobActionRequest{Force: req.Force, PurgeLog: req.PurgeLog}, "", true
}

func buildReview(w http.ResponseWriter, r *http.Request) (kubeadpv1alpha1.JobActionRequest, string, bool) {
	var req struct {
		ReviewerModel string `json:"reviewer_model"`
	}
	if !decodeOptionalJSON(w, r, &req) {
		return kubeadpv1alpha1.JobActionRequest{}, "", false
	}
	return kubeadpv1alpha1.JobActionRequest{Model: req.ReviewerModel}, "", true
}

func buildMessage(w http.ResponseWriter, r *http.Request) (kubeadpv1alpha1.JobActionRequest, string, bool) {
	var req struct {
		Text string `json:"text"`
	}
	if !decodeOptionalJSON(w, r, &req) {
		return kubeadpv1alpha1.JobActionRequest{}, "", false
	}
	if strings.TrimSpace(req.Text) == "" {
		writeError(w, http.StatusBadRequest, "BadRequest", "text is required")
		return kubeadpv1alpha1.JobActionRequest{}, "", false
	}
	return kubeadpv1alpha1.JobActionRequest{Prompt: req.Text}, "", true
}

func buildPause(w http.ResponseWriter, r *http.Request) (kubeadpv1alpha1.JobActionRequest, string, bool) {
	var req struct {
		Paused *bool `json:"paused"`
	}
	if !decodeOptionalJSON(w, r, &req) {
		return kubeadpv1alpha1.JobActionRequest{}, "", false
	}
	// The route is named pause: only an explicit false resumes.
	var reqType, over string
	if req.Paused != nil && !*req.Paused {
		reqType, over = "resume", "resumed"
	} else {
		reqType = "pause"
	}
	return kubeadpv1alpha1.JobActionRequest{Type: reqType}, over, true
}

func buildFork(w http.ResponseWriter, r *http.Request) (kubeadpv1alpha1.JobActionRequest, string, bool) {
	var req struct {
		Prompt string `json:"prompt"`
		Model  string `json:"model"`
	}
	if !decodeOptionalJSON(w, r, &req) {
		return kubeadpv1alpha1.JobActionRequest{}, "", false
	}
	return kubeadpv1alpha1.JobActionRequest{Prompt: req.Prompt, Model: req.Model}, "", true
}

func buildRevert(w http.ResponseWriter, r *http.Request) (kubeadpv1alpha1.JobActionRequest, string, bool) {
	var req struct {
		Commit string `json:"commit"`
	}
	if !decodeOptionalJSON(w, r, &req) {
		return kubeadpv1alpha1.JobActionRequest{}, "", false
	}
	return kubeadpv1alpha1.JobActionRequest{Commit: req.Commit}, "", true
}

func buildResume(w http.ResponseWriter, r *http.Request) (kubeadpv1alpha1.JobActionRequest, string, bool) {
	var req struct {
		Prompt string `json:"prompt"`
	}
	if !decodeOptionalJSON(w, r, &req) {
		return kubeadpv1alpha1.JobActionRequest{}, "", false
	}
	return kubeadpv1alpha1.JobActionRequest{Prompt: req.Prompt}, "", true
}
