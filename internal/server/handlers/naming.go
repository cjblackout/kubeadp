// Copyright Contributors to the kubeadp project

package handlers

import (
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/cjblackout/kubeadp/internal/names"
	"github.com/cjblackout/kubeadp/internal/server/types"
)

// nonDNSLabelChars matches any rune that is not a lowercase letter, digit or
// hyphen and is therefore not part of a Kubernetes DNS label.
var nonDNSLabelChars = regexp.MustCompile(`[^a-z0-9-]+`)
var multiHyphen = regexp.MustCompile(`-+`)

// displayNameToDNSLabel converts a display name into the longest DNS-label-safe
// prefix that can head a derived object name. It lowercases, turns every
// character that is not a lowercase letter, digit or hyphen into a hyphen,
// collapses runs of hyphens and trims leading and trailing hyphens. When the
// result is empty the display name has no usable character.
func displayNameToDNSLabel(displayName string) string {
	s := strings.ToLower(strings.TrimSpace(displayName))
	s = nonDNSLabelChars.ReplaceAllString(s, "-")
	s = multiHyphen.ReplaceAllString(s, "-")
	return strings.Trim(s, "-")
}

// computeResourceName derives a Kubernetes object Name for a session or a Job
// from its display name and the hosting agent's name. The name is
// "<display name as a DNS label>-<agent name>"; when that would exceed the
// 63-character DNS label limit, names.Bounded shortens it and appends a short
// hash of the full text, so two long display names stay different while the
// same input always produces the same name. The agent's own name is already a
// valid DNS label and is never modified (except that a name is always at least
// the agent name plus a hyphen, so the derived name can never collide with a
// run id). An empty or unusable display name is an error: the caller must keep
// its own behaviour when no display name is given.
func computeResourceName(displayName, agentName string) (string, error) {
	label := displayNameToDNSLabel(displayName)
	if label == "" {
		return "", fmt.Errorf("display name %q has no character that is usable in an object name", displayName)
	}
	return names.Bounded(label + "-" + agentName), nil
}

// controlChars matches the characters the display-name pattern of both CRDs
// refuses (Unicode Cc).
var controlChars = regexp.MustCompile(`\p{Cc}`)

// validateDisplayName refuses a display name the API server would refuse
// anyway - longer than the CRD maximum or containing a control character - and
// says which field is wrong, so the answer names the field before the request
// reaches the API server.
func validateDisplayName(displayName string) error {
	if n := utf8.RuneCountInString(displayName); n > 128 {
		return fmt.Errorf("displayName must be at most 128 characters (got %d)", n)
	}
	if controlChars.MatchString(displayName) {
		return fmt.Errorf("displayName must not contain control characters")
	}
	return nil
}

// HandleNamePreview serves the object Name the server would derive for a
// display name and agent name, without creating anything. It is the single
// place the naming rule lives so clients never duplicate it.
func HandleNamePreview(w http.ResponseWriter, r *http.Request) {
	var req types.NamePreviewRequest
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20) // 1 MiB limit
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "Invalid request body", err.Error())
		return
	}
	if req.AgentName == "" {
		writeError(w, http.StatusBadRequest, "Missing agentName", "agentName is required")
		return
	}
	if req.DisplayName == "" {
		writeJSON(w, http.StatusOK, types.NamePreviewResponse{Name: ""})
		return
	}
	if err := validateDisplayName(req.DisplayName); err != nil {
		writeError(w, http.StatusBadRequest, "Invalid displayName", err.Error())
		return
	}
	name, err := computeResourceName(req.DisplayName, req.AgentName)
	if err != nil {
		writeError(w, http.StatusBadRequest, "Invalid displayName", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, types.NamePreviewResponse{Name: name})
}
