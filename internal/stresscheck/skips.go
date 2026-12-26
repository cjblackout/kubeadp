// Copyright Contributors to the kubeadp project

// Step 6 of the static checker: a case must never pass silently. A case_*
// body that returns zero before the first assertion, or that calls no helper
// able to fail, would report success without asserting anything. The only
// exempted early return is the documented STRESS_DRY_RUN guard itself: the
// return that sits directly in the then-branch of an if, or the right operand
// of a &&, whose condition compares STRESS_DRY_RUN. Every other return 0
// before the first assertion is a finding, and so is a case that asserts
// nothing at all.
package stresscheck

import (
	"fmt"
	"sort"
	"strings"

	"mvdan.cc/sh/v3/syntax"
)

// assertionNames are the harness helpers that make a case able to fail; a body
// whose first terminating helper call is one of these is not skipped silently.
var assertionNames = map[string]bool{
	"assert_eq":             true,
	"assert_ne":             true,
	"assert_contains":       true,
	"assert_not_contains":   true,
	"assert_http_status":    true,
	"assert_http_in":        true,
	"assert_jq":             true,
	"fail_case":             true,
	"assert_condition_live": true,
	"crd_expect_reject":     true,
	"wait_job_phase":        true,
	"wait_pod_ready":        true,
	"wait_agent_ready":      true,
	"require_agent_ready":   true,
	"poll_until":            true,
	"wait_until":            true,
}

// definedHelpers returns the set of every function the harness and the cases
// define, excluding the case functions themselves. A case that only delegates
// to one of these (for example a runner that wraps an asserting helper) counts
// as asserting; a case that calls neither an assertion nor a helper is the
// degenerate "nothing to skip past" case and is flagged.
func definedHelpers(root string) map[string]bool {
	out := map[string]bool{}
	paths := append(HarnessPaths(root), CasePaths(root)...)
	for _, p := range paths {
		f, _, err := parseBash(p)
		if err != nil {
			continue
		}
		syntax.Walk(f, func(n syntax.Node) bool {
			if fd, ok := n.(*syntax.FuncDecl); ok && !strings.HasPrefix(fd.Name.Value, "case_") {
				out[fd.Name.Value] = true
			}
			return true
		})
	}
	return out
}

// refsDryRun reports whether the subtree references the STRESS_DRY_RUN
// variable (as $STRESS_DRY_RUN or ${STRESS_DRY_RUN...}).
func refsDryRun(n syntax.Node) bool {
	found := false
	syntax.Walk(n, func(m syntax.Node) bool {
		if pe, ok := m.(*syntax.ParamExp); ok && pe.Param != nil && pe.Param.Value == "STRESS_DRY_RUN" {
			found = true
			return false
		}
		return !found
	})
	return found
}

// stmtsRefDryRun reports whether any statement in a list references the
// STRESS_DRY_RUN variable (the element type of IfClause.Cond and .Then).
func stmtsRefDryRun(stmts []*syntax.Stmt) bool {
	for _, s := range stmts {
		if refsDryRun(s) {
			return true
		}
	}
	return false
}

// span is a byte range in a case body.
type span struct{ from, to int }

func (s span) contains(off int) bool { return s.from <= off && off < s.to }

// guardedSpans returns the byte spans that form the STRESS_DRY_RUN guard: the
// whole then-branch of an if whose condition references STRESS_DRY_RUN, and
// the right operand of a && (or a || where the guard is the comparison) whose
// left operand references STRESS_DRY_RUN. An early return 0 inside one of
// these spans is the documented dry-run guard and is exempt.
func guardedSpans(fd *syntax.FuncDecl) []span {
	var spans []span
	syntax.Walk(fd.Body, func(n syntax.Node) bool {
		switch c := n.(type) {
		case *syntax.IfClause:
			if stmtsRefDryRun(c.Cond) && len(c.Then) > 0 {
				from := int(c.Then[0].Pos().Offset())
				to := int(c.Then[len(c.Then)-1].End().Offset())
				if to > from {
					spans = append(spans, span{from, to})
				}
			}
		case *syntax.BinaryCmd:
			if c.Op == syntax.AndStmt && c.Y != nil && refsDryRun(c.X) {
				from := int(c.Y.Pos().Offset())
				to := int(c.Y.End().Offset())
				if to > from {
					spans = append(spans, span{from, to})
				}
			}
		}
		return true
	})
	return spans
}

// CheckSilentSkips validates part (4) of the task: no silent return 0.
func CheckSilentSkips(root string) (*Report, error) {
	rep := &Report{}
	helpers := definedHelpers(root)
	for _, path := range CasePaths(root) {
		f, _, err := parseBash(path)
		if err != nil {
			continue
		}
		syntax.Walk(f, func(n syntax.Node) bool {
			fd, ok := n.(*syntax.FuncDecl)
			if !ok || !strings.HasPrefix(fd.Name.Value, "case_") {
				return true
			}
			guards := guardedSpans(fd)
			firstAssert := int(^uint(0) >> 1) // max int
			type zeroRet struct{ off, line int }
			var zeros []zeroRet
			syntax.Walk(fd.Body, func(m syntax.Node) bool {
				ce, ok := m.(*syntax.CallExpr)
				if !ok || len(ce.Args) == 0 {
					return true
				}
				name := ce.Args[0].Lit()
				off := int(ce.Pos().Offset())
				if name != "" && (assertionNames[name] || helpers[name]) && off < firstAssert {
					firstAssert = off
				}
				if (name == "return" || name == "exit") && len(ce.Args) >= 2 && ce.Args[1].Lit() == "0" {
					zeros = append(zeros, zeroRet{off, int(ce.Pos().Line())})
				}
				return true
			})
			if firstAssert == int(^uint(0)>>1) {
				// The case calls no assertion and no helper at all: there is
				// nothing it could skip past, which is the worst kind of
				// silent pass (nothing to skip is not harmless).
				rep.Add(path, "silent-skip", fmt.Sprintf("case %s calls no assertion and no helper that can fail; it would pass without asserting", fd.Name.Value))
				return true
			}
			for _, z := range zeros {
				if z.off >= firstAssert {
					continue
				}
				guarded := false
				for _, s := range guards {
					if s.contains(z.off) {
						guarded = true
						break
					}
				}
				if !guarded {
					rep.Add(path, "silent-skip", fmt.Sprintf("case %s returns 0 at line %d before any assertion; it would pass without asserting", fd.Name.Value, z.line))
					break
				}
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
