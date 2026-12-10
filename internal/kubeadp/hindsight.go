// Copyright Contributors to the kubeadp project

package kubeadp

import (
	"fmt"
	"strings"
	"unicode/utf8"
)

// IsAllowedBankChar reports whether r is permitted in a Hindsight bank name ([A-Za-z0-9._-]).
func IsAllowedBankChar(r rune) bool {
	return (r >= 'a' && r <= 'z') ||
		(r >= 'A' && r <= 'Z') ||
		(r >= '0' && r <= '9') ||
		r == '.' || r == '_' || r == '-'
}

// IsValidBankName reports whether name is a valid Hindsight bank name.
// A valid bank name is non-empty, at most 64 chars, uses only [A-Za-z0-9._-],
// does not start with '-' or '.', and contains no '/' or '..'.
func IsValidBankName(name string) bool {
	if name == "" || utf8.RuneCountInString(name) > 64 {
		return false
	}
	if strings.HasPrefix(name, "-") || strings.HasPrefix(name, ".") {
		return false
	}
	if strings.Contains(name, "/") || strings.Contains(name, "..") {
		return false
	}
	for _, r := range name {
		if !IsAllowedBankChar(r) {
			return false
		}
	}
	return true
}

// NormalizeBankName repairs an arbitrary string so it is a valid Hindsight bank name.
// Mirrors src/kubeadp-agent/src/core/hindsight.rs normalize_bank_name.
func NormalizeBankName(name string) string {
	var replaced strings.Builder
	replaced.Grow(len(name))
	for _, r := range name {
		if IsAllowedBankChar(r) {
			replaced.WriteRune(r)
		} else {
			replaced.WriteByte('-')
		}
	}
	trimmed := strings.TrimLeft(replaced.String(), "-.")
	var collapsed strings.Builder
	collapsed.Grow(len(trimmed))
	var last rune
	hasLast := false
	for _, r := range trimmed {
		if (r == '-' || r == '.') && hasLast && last == r {
			continue
		}
		collapsed.WriteRune(r)
		last = r
		hasLast = true
	}
	res := collapsed.String()
	if utf8.RuneCountInString(res) > 64 {
		runes := []rune(res)
		res = string(runes[:64])
	}
	if res == "" {
		return "bank"
	}
	return res
}

// ValidateBankName returns an error if name is non-empty and not a valid Hindsight bank name.
func ValidateBankName(name string) error {
	if name == "" || IsValidBankName(name) {
		return nil
	}
	return fmt.Errorf(
		"invalid hindsight bank name %q: must be at most 64 chars, use only [A-Za-z0-9._-], "+
			"and not start with '-' or '.' or contain '/' or '..'",
		name,
	)
}
