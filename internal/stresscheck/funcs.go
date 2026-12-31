// Copyright Contributors to the kubeadp project

// Step 1 of the static checker: validate the function calls of every stress
// case against the functions the harness and the other cases define. A case
// file is parsed as bash; anything that does not parse is a finding. Every
// function name a case calls that contains an underscore, is defined nowhere
// in tests/stress and is no command of the image is reported. A case_*
// function that the runner never selects (its definition line does not match
// the discovery regex) and any function name defined twice are also reported.
package stresscheck

import (
	"bytes"
	"fmt"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"mvdan.cc/sh/v3/syntax"
)

// discoverRe is the regex the runner uses to select cases (run.sh:
// re.match(r'^(case_[a-z0-9_]+)\(\)\s*\{', line)), anchored at line start.
var discoverRe = regexp.MustCompile(`^(case_[a-z0-9_]+)\(\)\s*\{`)

// parseBash parses one shell file as bash. It returns the parsed File or an
// error, in which case the file is reported as a finding.
func parseBash(path string) (*syntax.File, []byte, error) {
	raw, err := ReadFile(path)
	if err != nil {
		return nil, nil, err
	}
	p := syntax.NewParser(syntax.Variant(syntax.LangBash))
	f, err := p.Parse(bytes.NewReader(raw), path)
	if err != nil {
		return nil, raw, err
	}
	return f, raw, nil
}

// CheckFunctions validates part (a) function calls and part (b) duplicate or
// unselected case functions over all case files.
func CheckFunctions(root string) (*Report, error) {
	rep := &Report{}
	paths := append(HarnessPaths(root), CasePaths(root)...)

	type parsed struct {
		path string
		raw  []byte
		file *syntax.File
		err  error
	}
	files := make([]parsed, 0, len(paths))
	for _, p := range paths {
		f, raw, err := parseBash(p)
		files = append(files, parsed{path: p, raw: raw, file: f, err: err})
		if err != nil {
			rep.Add(p, "parse", fmt.Sprintf("does not parse as bash: %v", err))
		}
	}

	// defined records every function name and the file that first defines it.
	defined := map[string]string{}
	first := map[string]string{}
	for _, pr := range files {
		if pr.err != nil {
			continue
		}
		local := map[string]bool{}
		lines := strings.Split(string(pr.raw), "\n")
		syntax.Walk(pr.file, func(n syntax.Node) bool {
			fd, ok := n.(*syntax.FuncDecl)
			if !ok {
				return true
			}
			name := fd.Name.Value
			defined[name] = pr.path
			if prev, ex := first[name]; ex {
				if prev == pr.path || local[name] {
					rep.Add(pr.path, "dup-func", fmt.Sprintf("function %s is defined more than once", name))
				} else {
					rep.Add(pr.path, "dup-func", fmt.Sprintf("function %s is also defined in %s", name, filepath.Base(prev)))
				}
			} else {
				first[name] = pr.path
			}
			local[name] = true
			if strings.HasPrefix(name, "case_") {
				ln := int(fd.Pos().Line())
				defLine := ""
				if ln >= 1 && ln <= len(lines) {
					defLine = lines[ln-1]
				}
				if !discoverRe.MatchString(defLine) {
					rep.Add(pr.path, "unselected-case", fmt.Sprintf("case %s is never selected by the runner (definition %q)", name, strings.TrimSpace(defLine)))
				}
			}
			return true
		})
	}

	// Calls: inside every case_* body, a command whose name holds an underscore
	// and is defined nowhere in tests/stress is reported.
	for _, pr := range files {
		if pr.err != nil {
			continue
		}
		syntax.Walk(pr.file, func(n syntax.Node) bool {
			fd, ok := n.(*syntax.FuncDecl)
			if !ok || !strings.HasPrefix(fd.Name.Value, "case_") {
				return true
			}
			seen := map[string]bool{}
			syntax.Walk(fd.Body, func(m syntax.Node) bool {
				ce, ok := m.(*syntax.CallExpr)
				if !ok || len(ce.Args) == 0 {
					return true
				}
				name := ce.Args[0].Lit()
				if strings.Contains(name, "_") && defined[name] == "" {
					if !seen[name] {
						seen[name] = true
						rep.Add(pr.path, "undefined-func", fmt.Sprintf("case %s calls %q which is not defined in the harness or in any case", fd.Name.Value, name))
					}
				}
				return true
			})
			return true
		})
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
