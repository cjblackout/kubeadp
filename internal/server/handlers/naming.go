// Copyright Contributors to the kubeadp project

package handlers

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"strings"

	kvalidation "k8s.io/apimachinery/pkg/util/validation"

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

// hashSuffix returns a short, deterministic SHA-256 suffix (a hyphen plus
// 8 hex characters, 9 bytes) for the given text, used to keep long derived
// names collision-free and within Kubernetes DNS label limits.
func hashSuffix(text string) string {
	sum := sha256.Sum256([]byte(text))
	return "-" + hex.EncodeToString(sum[:4])
}

// computeResourceName derives a Kubernetes object Name for a session or a Job
// from its display name and the hosting agent's name. The name is
// "<display name as a DNS label>-<agent name>"; when that would exceed the
// 63-character DNS label limit, the display part is shortened and a short hash
// of the full text is appended, so two long display names stay different while
// the same input always produces the same name. The agent's own name is already
// a valid DNS label and is never modified (except that a name is always at
// least the agent name plus a hyphen, so the derived name can never collide
// with a run id). An empty or unusable display name is an error: the caller
// must keep its own behaviour when no display name is given.
func computeResourceName(displayName, agentName string) (string, error) {
	label := displayNameToDNSLabel(displayName)
	if label == "" {
		return "", fmt.Errorf("display name %q has no character that is usable in an object name", displayName)
	}
	candidate := label + "-" + agentName
	if len(candidate) <= kvalidation.DNS1123LabelMaxLength {
		return candidate, nil
	}
	// Shorten the display part and append the hash of the full candidate so the
	// result stays within 63 characters and remains deterministic and unique.
	suffix := hashSuffix(candidate)
	keep := kvalidation.DNS1123LabelMaxLength - len(suffix)
	head := strings.TrimRight(candidate[:keep], "-")
	return head + suffix, nil
}

// HandleNamePreview serves the object Name the server would derive for a
// display name and agent name, without creating anything. It is the single
// place the naming rule lives so clients never duplicate it.
func HandleNamePreview(w http.ResponseWriter, r *http.Request) {
	var req types.NamePreviewRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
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
	name, err := computeResourceName(req.DisplayName, req.AgentName)
	if err != nil {
		writeError(w, http.StatusBadRequest, "Invalid displayName", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, types.NamePreviewResponse{Name: name})
}
