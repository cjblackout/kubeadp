// Copyright Contributors to the kubeadp project

// Step 4 of the static checker: a case must only assert condition types (via
// assert_condition_live) and kubeadp.io annotations/labels/finalizers that
// exist in the product source (api/ and internal/). A type or key that has
// been renamed or removed is a finding.
package stresscheck

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"mvdan.cc/sh/v3/syntax"
)

// annotationRe finds kubeadp.io/... tokens in a case. The character right
// before "kubeadp.io/" is checked so that stress.kubeadp.io/... and
// projects.kubeadp.io/... (which are not annotations) are not matched.
var annotationRe = regexp.MustCompile(`kubeadp\.io/[A-Za-z0-9._/-]+`)

// isAnnotationToken reports whether the token starting at i in raw is an exact
// kubeadp.io key rather than part of a longer domain.
func isAnnotationToken(raw string, i int) bool {
	if i == 0 {
		return true
	}
	c := raw[i-1]
	return c != '.' && !(c >= 'a' && c <= 'z') && !(c >= 'A' && c <= 'Z') && !(c >= '0' && c <= '9') && c != '-'
}

// productSource concatenates the Go files under api/ and internal/ so that a
// literal that appears anywhere in the product can be checked with a Contains.
func productSource(root string) (string, error) {
	var b strings.Builder
	for _, dir := range []string{"api", "internal"} {
		err := filepath.Walk(filepath.Join(root, dir), func(path string, info os.FileInfo, err error) error {
			if err != nil {
				return err
			}
			if info.IsDir() || !strings.HasSuffix(path, ".go") {
				return nil
			}
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			b.Write(data)
			b.WriteByte('\n')
			return nil
		})
		if err != nil {
			return "", err
		}
	}
	return b.String(), nil
}

// CheckConditions validates part (e): asserted condition types and kubeadp.io
// annotations exist in the product source.
func CheckConditions(root string) (*Report, error) {
	rep := &Report{}
	prod, err := productSource(root)
	if err != nil {
		return nil, err
	}
	for _, path := range CasePaths(root) {
		f, raw, err := parseBash(path)
		if err != nil {
			continue
		}
		// Condition types asserted by assert_condition_live.
		syntax.Walk(f, func(n syntax.Node) bool {
			ce, ok := n.(*syntax.CallExpr)
			if !ok || len(ce.Args) < 5 || ce.Args[0].Lit() != "assert_condition_live" {
				return true
			}
			typ := ce.Args[4].Lit()
			if typ == "" || strings.Contains(prod, `"`+typ+`"`) {
				return true
			}
			rep.Add(path, "condition", fmt.Sprintf("case asserts condition type %q not present in api/ or internal/", typ))
			return true
		})
		// kubeadp.io annotations, labels and finalizers.
		text := string(raw)
		seen := map[string]bool{}
		for _, idx := range annotationRe.FindAllStringIndex(text, -1) {
			key := text[idx[0]:idx[1]]
			if seen[key] || !isAnnotationToken(text, idx[0]) {
				continue
			}
			seen[key] = true
			if strings.Contains(prod, `"`+key+`"`) {
				continue
			}
			rep.Add(path, "annotation", fmt.Sprintf("kubeadp.io key %q not present in api/ or internal/", key))
		}
	}
	sort.Slice(rep.Items, func(a, b int) bool {
		if rep.Items[a].File != rep.Items[b].File {
			return rep.Items[a].File < rep.Items[b].File
		}
		if rep.Items[a].Kind != rep.Items[b].Kind {
			return rep.Items[a].Kind < rep.Items[b].Kind
		}
		return rep.Items[a].Msg < rep.Items[b].Msg
	})
	return rep, nil
}
