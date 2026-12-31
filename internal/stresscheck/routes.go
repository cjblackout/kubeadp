// Copyright Contributors to the kubeadp project

// Step 2 of the static checker: every literal REST path a case passes to
// rest_call must have a matching route in internal/server/authz.go
// (RouteAuthzTable). Dynamic and proxy paths that cannot name a route in the
// table are left to the product (only clearly invalid literal paths are
// reported), so the check never flags real behaviour that is deliberately not
// in the authz table.
package stresscheck

import (
	"fmt"
	"regexp"
	"sort"
	"strings"

	"github.com/cjblackout/kubeadp/internal/server"
	"mvdan.cc/sh/v3/syntax"
)

// exemptRoutes are real server routes that are deliberately absent from the
// authz table: authenticated metadata endpoints (/api/v1/info, /api/v1/features)
// and the A2A mesh routes that are authorized by A2APolicy rather than by the
// SubjectAccessReview table.
var exemptRoutes = map[string]bool{
	"/api/v1/info":            true,
	"/api/v1/features":        true,
	"/api/v1/a2a/v1/messages": true,
	"/api/v1/a2a/v1/read":     true,
	"/api/v1/a2a/v1/policy":   true,
	"/api/v1/a2a/deliver":     true,
}

// intentionalNegatives are literal /api/v1 paths that a case deliberately
// uses as an unlisted-route negative test: the case asserts the endpoint is
// refused (default-deny or a removed endpoint) because it is NOT in the authz
// table. They are not checker findings, so we do not flag them.
var intentionalNegatives = map[string]bool{
	"/api/v1/nonexistent-unlisted-route":        true,
	"/api/v1/namespaces/x/serviceaccounts":      true,
	"/api/v1/namespaces/x/agents/x/worker/logs": true,
}

// patternToRegex converts a chi route pattern to an anchored regex, treating
// {placeholder} segments as a wildcard path element.
func patternToRegex(p string) *regexp.Regexp {
	var b strings.Builder
	for i := 0; i < len(p); {
		if p[i] == '{' {
			j := i + 1
			for j < len(p) && p[j] != '}' {
				j++
			}
			if j < len(p) {
				b.WriteString("[^/]+")
				i = j + 1
			} else {
				b.WriteString("\\{")
				i++
			}
			continue
		}
		c := p[i]
		if strings.ContainsRune(`.^$*+?()[]{}\|"'\`, rune(c)) {
			b.WriteByte('\\')
		}
		b.WriteByte(c)
		i++
	}
	// A chi subroute mounted at ".../roles" with a "/" handler serves
	// ".../roles/" and ".../roles" equivalently for the same endpoint, so let
	// the trailing slash be optional.
	return regexp.MustCompile("^" + strings.TrimSuffix(b.String(), "/") + "/?$")
}

// normalizeRESTCandidate replaces shell variable references with the literal
// segment placeholder "x" and strips surrounding quotes so it can be matched
// against a route pattern.
func normalizeRESTCandidate(path string) string {
	reVar := regexp.MustCompile(`\$\{[A-Za-z_][A-Za-z0-9_]*\}|\$[A-Za-z_][A-Za-z0-9_]*`)
	p := reVar.ReplaceAllString(path, "x")
	p = strings.Trim(p, `"'`)
	p = strings.TrimRight(p, ".,);]")
	return p
}

// routeCandidate returns the normalized route path to check for a rest_call
// argument, or "" when the path cannot be checked statically. Only full literal
// /api/v1 paths are checked: paths assembled from a base variable, proxy paths
// under .../worker/api/v1/, path-traversal negative tests and non-API paths are
// all left to the product.
func routeCandidate(rawText string) string {
	s := strings.Trim(rawText, " \t\"'")
	if !strings.HasPrefix(s, "/api/v1/") {
		return ""
	}
	if i := strings.IndexByte(s, '?'); i >= 0 {
		s = s[:i]
	}
	if strings.Contains(s, "..") {
		return ""
	}
	if strings.Contains(s, "/worker/") {
		// The whole worker-proxy passthrough family (…/worker/info,
		// …/worker/logs, …/worker/{endpoint}, …/worker/api/v1/…) forwards to
		// the worker's own routes.json surface rather than to a single authz
		// table route, so these paths are never checked against the table.
		return ""
	}
	return normalizeRESTCandidate(s)
}

// wordText returns the literal source text of a word, stripped of surrounding
// quotes, using the raw file bytes at the word's position.
func wordText(raw []byte, w *syntax.Word) string {
	lo, hi := int(w.Pos().Offset()), int(w.End().Offset())
	if lo < 0 || hi > len(raw) || lo >= hi {
		return ""
	}
	return string(raw[lo:hi])
}

// CheckRoutes validates part (d): literal REST paths passed to rest_call have a
// route.
func CheckRoutes(root string) (*Report, error) {
	rep := &Report{}
	var routes []*regexp.Regexp
	for _, r := range server.RouteAuthzTable {
		if r.Pattern == "" {
			continue
		}
		routes = append(routes, patternToRegex(r.Pattern))
	}
	for _, path := range CasePaths(root) {
		f, raw, err := parseBash(path)
		if err != nil {
			// Parse errors are reported by CheckFunctions; skip here.
			continue
		}
		seen := map[string]bool{}
		syntax.Walk(f, func(n syntax.Node) bool {
			ce, ok := n.(*syntax.CallExpr)
			if !ok || len(ce.Args) < 4 || ce.Args[0].Lit() != "rest_call" {
				return true
			}
			cand := routeCandidate(wordText(raw, ce.Args[3]))
			if cand == "" || seen[cand] {
				return true
			}
			seen[cand] = true
			if exemptRoutes[cand] {
				return true
			}
			if intentionalNegatives[cand] {
				return true
			}
			matched := false
			for _, re := range routes {
				if re.MatchString(cand) {
					matched = true
					break
				}
			}
			if !matched {
				rep.Add(path, "route", fmt.Sprintf("REST path %q has no route in internal/server/authz.go", cand))
			}
			return true
		})
	}
	sort.Slice(rep.Items, func(a, b int) bool {
		if rep.Items[a].File != rep.Items[b].File {
			return rep.Items[a].File < rep.Items[b].File
		}
		return rep.Items[a].Msg < rep.Items[b].Msg
	})
	return rep, nil
}
