// Copyright Contributors to the kubeadp project

// Step 3 of the static checker: a spec or status field that a case names in a
// manifest, a patch or a jsonpath must exist in the CRD schema in deploy/crds.
// Free-form schema nodes (x-kubernetes-preserve-unknown-fields and
// additionalProperties) stop the walk. A manifest that cannot be parsed because
// of embedded shell is counted and listed, not failed.
package stresscheck

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	"mvdan.cc/sh/v3/syntax"
	"sigs.k8s.io/yaml"
)

// crdSchema holds the flattened field sets of one CRD's spec/status schema.
type crdSchema struct {
	kindLow string
	plural  string
	exact   map[string]bool // every schema node path
	free    map[string]bool // free-form prefixes (stop and allow anything below)
}

func isFree(node *apiextensionsv1.JSONSchemaProps) bool {
	if node == nil {
		return false
	}
	if node.XPreserveUnknownFields != nil && *node.XPreserveUnknownFields {
		return true
	}
	if node.AdditionalProperties != nil && (node.AdditionalProperties.Schema != nil || node.AdditionalProperties.Allows) {
		return true
	}
	return false
}

func walkProps(node *apiextensionsv1.JSONSchemaProps, prefix string, exact, free map[string]bool) {
	if node == nil || isFree(node) {
		if node != nil {
			free[prefix] = true
		}
		return
	}
	exact[prefix] = true
	if node.Type == "array" && node.Items != nil && node.Items.Schema != nil {
		walkProps(node.Items.Schema, prefix+"[]", exact, free)
	}
	for name, child := range node.Properties {
		c := child
		walkProps(&c, prefix+"."+name, exact, free)
	}
}

// validPath reports whether p names a schema path: either it is an exact node
// or it sits below a free-form ancestor.
func (s *crdSchema) validPath(p string) bool {
	if s.exact[p] {
		return true
	}
	cur := p
	for {
		i := strings.LastIndexAny(cur, ".[")
		if i < 0 {
			return false
		}
		cur = cur[:i]
		if s.free[cur] {
			return true
		}
		if s.exact[cur] {
			return false
		}
	}
}

// loadCRDs parses every deploy/crds/kubeadp.io_*.yaml into a schema, indexed by
// both the plural and the lowercased kind.
func loadCRDs(root string) (map[string]*crdSchema, error) {
	paths, err := filepath.Glob(filepath.Join(root, "deploy", "crds", "kubeadp.io_*.yaml"))
	if err != nil {
		return nil, err
	}
	schemas := map[string]*crdSchema{}
	for _, p := range paths {
		b, err := os.ReadFile(p)
		if err != nil {
			return nil, err
		}
		var crd apiextensionsv1.CustomResourceDefinition
		if err := yaml.Unmarshal(b, &crd); err != nil {
			return nil, fmt.Errorf("%s: %w", p, err)
		}
		if len(crd.Spec.Versions) == 0 || crd.Spec.Versions[0].Schema == nil ||
			crd.Spec.Versions[0].Schema.OpenAPIV3Schema == nil {
			continue
		}
		s := &crdSchema{
			kindLow: strings.ToLower(crd.Spec.Names.Kind),
			plural:  crd.Spec.Names.Plural,
			exact:   map[string]bool{},
			free:    map[string]bool{},
		}
		props := crd.Spec.Versions[0].Schema.OpenAPIV3Schema.Properties
		sp, st := props["spec"], props["status"]
		walkProps(&sp, "spec", s.exact, s.free)
		walkProps(&st, "status", s.exact, s.free)
		schemas[s.plural] = s
		schemas[s.kindLow] = s
	}
	return schemas, nil
}

// heredocText reconstructs the text of a heredoc redirect, replacing parameter
// expansions with the literal placeholder word "VALUE" so it can be parsed as
// YAML.
func heredocText(raw []byte, rd *syntax.Redirect) string {
	if rd.Hdoc == nil {
		return ""
	}
	var b strings.Builder
	for _, part := range rd.Hdoc.Parts {
		if lit, ok := part.(*syntax.Lit); ok {
			b.WriteString(lit.Value)
		} else {
			b.WriteString("VALUE")
		}
	}
	return b.String()
}

// flattenMap collects every leaf path under a YAML/JSON value, using [] for
// array elements.
func flattenMap(v interface{}, prefix string, out *[]string) {
	switch t := v.(type) {
	case map[string]interface{}:
		for k, val := range t {
			flattenMap(val, prefix+"."+k, out)
		}
	case []interface{}:
		for _, item := range t {
			flattenMap(item, prefix+"[]", out)
		}
	default:
		*out = append(*out, prefix)
	}
}

// checkDoc parses raw YAML (a manifest or a patch) and validates every
// spec/status field against the schema of its kind. An unparseable document is
// listed as a yaml-parse note, not failed.
func checkDoc(rep *Report, file string, schemas map[string]*crdSchema, raw, note string) {
	var doc map[string]interface{}
	if err := yaml.Unmarshal([]byte(raw), &doc); err != nil || doc == nil {
		if raw != "" {
			rep.Add(file, "yaml-parse", fmt.Sprintf("%s is not parseable YAML: %v", note, err))
		}
		return
	}
	apiVersion, _ := doc["apiVersion"].(string)
	kind, _ := doc["kind"].(string)
	group := ""
	if i := strings.Index(apiVersion, "/"); i >= 0 {
		group = apiVersion[:i]
	}
	if group != "kubeadp.io" || kind == "" {
		return
	}
	sch := schemas[strings.ToLower(kind)]
	if sch == nil {
		rep.Add(file, "crd-field", fmt.Sprintf("%s references unknown kubeadp kind %q", note, kind))
		return
	}
	var paths []string
	if spec, ok := doc["spec"]; ok {
		flattenMap(spec, "spec", &paths)
	}
	if status, ok := doc["status"]; ok {
		flattenMap(status, "status", &paths)
	}
	for _, p := range paths {
		if !sch.validPath(p) {
			rep.Add(file, "crd-field", fmt.Sprintf("%s field %q does not exist in the %s CRD", note, p, sch.plural))
		}
	}
}

// ceKubectl reports whether a call's command is kubectl or the harness kctl.
func ceKubectl(ce *syntax.CallExpr) bool {
	if len(ce.Args) == 0 {
		return false
	}
	name := ce.Args[0].Lit()
	return name == "kubectl" || name == "kctl"
}

// jsonpathRaw extracts the expression inside braces of a jsonpath= argument.
func jsonpathRaw(arg string) string {
	if !strings.HasPrefix(arg, "jsonpath=") {
		return ""
	}
	s := arg[len("jsonpath="):]
	i := strings.Index(s, "{")
	j := strings.LastIndex(s, "}")
	if i < 0 || j <= i {
		return ""
	}
	return s[i+1 : j]
}

// exprToPath converts a jsonpath body such as .status.access.bindings[0].state
// into the dotted path convention "status.access.bindings[].state". Complex
// expressions (filters, @, quotes) yield an empty string.
func exprToPath(e string) string {
	if strings.Contains(e, "?(") || strings.ContainsAny(e, "@$'\"(") {
		return ""
	}
	if !strings.HasPrefix(e, ".status") && !strings.HasPrefix(e, ".spec") {
		return ""
	}
	e = strings.TrimPrefix(e, ".")
	e = regexp.MustCompile(`\[\d+\]`).ReplaceAllString(e, "[]")
	for _, r := range e {
		if !(r == '.' || r == '[' || r == ']' || r == '_' || r == '-' ||
			(r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9')) {
			return ""
		}
	}
	return e
}

// checkJSONPath validates a jsonpath expression against the CRD of the resource
// the kubectl get/patch command targets.
func checkJSONPath(rep *Report, file string, schemas map[string]*crdSchema, ce *syntax.CallExpr, expr string) {
	plural := ""
	for i, w := range ce.Args {
		l := w.Lit()
		if l == "get" || l == "patch" {
			if i+1 < len(ce.Args) {
				plural = ce.Args[i+1].Lit()
			}
			break
		}
	}
	sch := schemas[plural]
	if sch == nil {
		return // pod/service raw resources, not a kubeadp CRD
	}
	path := exprToPath(expr)
	if path == "" || sch.validPath(path) {
		return
	}
	rep.Add(file, "crd-field", fmt.Sprintf("jsonpath field %q does not exist in the %s CRD", path, plural))
}

// CheckCRDFields validates part (c): manifest, patch and jsonpath fields.
func CheckCRDFields(root string) (*Report, error) {
	rep := &Report{}
	schemas, err := loadCRDs(root)
	if err != nil {
		return nil, err
	}
	for _, path := range CasePaths(root) {
		f, raw, err := parseBash(path)
		if err != nil {
			continue
		}
		syntax.Walk(f, func(n syntax.Node) bool {
			switch st := n.(type) {
			case *syntax.Stmt:
				for _, rd := range st.Redirs {
					if rd.Op == syntax.Hdoc || rd.Op == syntax.DashHdoc {
						checkDoc(rep, path, schemas, heredocText(raw, rd), "document")
					}
				}
			case *syntax.CallExpr:
				kubectl := ceKubectl(st)
				for i, w := range st.Args {
					arg := wordText(raw, w)
					if kubectl && arg == "--patch" && i+1 < len(st.Args) {
						checkDoc(rep, path, schemas, wordText(raw, st.Args[i+1]), "patch")
					}
					if kubectl && strings.HasPrefix(arg, "--patch=") {
						checkDoc(rep, path, schemas, strings.TrimPrefix(arg, "--patch="), "patch")
					}
					if js := jsonpathRaw(arg); js != "" {
						checkJSONPath(rep, path, schemas, st, js)
					}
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
