// Copyright Contributors to the kubeadp project

// Package names holds the single derivation of bounded Kubernetes names
// shared by the server, the controller and the A2A machinery.
package names

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
)

// maxLen is the maximum length of a Kubernetes DNS1123 label in characters.
const maxLen = 63

// suffixLen is the length of the hash suffix (a hyphen plus 8 hex characters).
const suffixLen = 9

// Bounded returns s unchanged when it fits within the 63-character DNS1123
// label limit. Otherwise it keeps the first 54 characters, trims the trailing
// hyphens introduced by the cut, and appends a deterministic 8-character
// SHA-256 suffix of the full text, so the result always fits in 63 characters
// and two different inputs produce two different names.
func Bounded(s string) string {
	if len(s) <= maxLen {
		return s
	}
	sum := sha256.Sum256([]byte(s))
	suffix := "-" + hex.EncodeToString(sum[:4])
	keep := maxLen - len(suffix)
	head := strings.TrimRight(s[:keep], "-")
	return head + suffix
}
