// Copyright Contributors to the kubeadp project

// Stop 6 of the static checker: a case must never pass silently. A
// case_* body that returns zero before it has called an asserting helper
// (and is not the documented STRESS_DRY_RUN guard) is a silent skip and a
// finding: the case would report success without asserting anything.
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

// CheckSilentSkips validates part (4) of the task: no silent return 0.
func CheckSilentSkips(root string) (*Report, error) {
	rep := &Report{}
	for _, path := range CasePaths(root) {
		f, raw, err := parseBash(path)
		if err != nil {
			continue
		}
		syntax.Walk(f, func(n syntax.Node) bool {
			fd, ok := n.(*syntax.FuncDecl)
			if !ok || !strings.HasPrefix(fd.Name.Value, "case_") {
				return true
			}
			bodyText := bodyText(raw, fd)
			// The documented dry-run guard returns early on purpose.
			if strings.Contains(bodyText, "STRESS_DRY_RUN") {
				return true
			}
			firstAssert := int(^uint(0) >> 1) // max int
			type zeroRet struct{ off, line int }
			var zeros []zeroRet
			syntax.Walk(fd.Body, func(m syntax.Node) bool {
				ce, ok := m.(*syntax.CallExpr)
				if !ok || len(ce.Args) == 0 {
					return true
				}
				name := ce.Args[0].Lit()
				off := ce.Pos().Offset()
				if assertionNames[name] && off < firstAssert {
					firstAssert = off
				}
				if (name == "return" || name == "exit") && len(ce.Args) >= 2 && ce.Args[1].Lit() == "0" {
					zeros = append(zeros, zeroRet{off, ce.Pos().Line()})
				}
				return true
			})
			if firstAssert == int(^uint(0)>>1) {
				// No asserting helper called anywhere in the body; nothing to skip past.
				return true
			}
			for _, z := range zeros {
				if z.off < firstAssert {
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

// bodyText returns the raw source of a function body.
func bodyText(raw []byte, fd *syntax.FuncDecl) string {
	lo, hi := fd.Body.Pos().Offset(), fd.Body.End().Offset()
	if lo < 0 || hi > len(raw) || lo >= hi {
		return ""
	}
	return string(raw[lo:hi])
}
