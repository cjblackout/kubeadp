// Copyright Contributors to the kubeadp project

// Step 3 of the static checker: a spec or status field that a case names in a
// manifest, a patch or a jsonpath must exist in the CRD schema in deploy/crds.
// Free-form schema nodes (x-kubernetes-preserve-unknown-fields and
// additionalProperties) stop the walk. A heredoc commonly holds several YAML
// documents separated by "---"; each is checked on its own. A document or patch
// that cannot be parsed is counted and reported (unless it is on the short
// allow-list with a reason); a growing share of unparseable documents fails the
// suite, so nothing is silently skipped.
package stresscheck

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	apimachyaml "k8s.io/apimachinery/pkg/util/yaml"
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

// crdCounts reports how many documents, patches and jsonpath expressions were
// examined and how many were passed over without field checking.
type crdCounts struct {
	docs       int // heredoc YAML documents tried
	patches    int // kubeadp patches checked
	jsonpaths  int // jsonpath expressions examined
	passedOver int // documents or patches that could not be parsed/checked
}

// manifestLine tells a Kubernetes manifest from any other heredoc.
var manifestLine = regexp.MustCompile(`(?m)^\s*(-\s+)?apiVersion:`)

// CRDCounts holds the counts of the last full run; it feeds the final report
// and the passed-over bound in the test.
var CRDCounts crdCounts

// unparseableAllow is the short list of heredocs that are intentionally not
// static YAML, each with the reason. Keyed by "<basename>/<function>".
var unparseableAllow = map[string]string{
	"04-cronjobs.sh/_cj_apply":                                            "description field interleaves positional parameters, which render as two adjacent YAML scalars",
	"10-security.sh/case_security_05_run_access_vap_matrix":               "access.roles list is injected from a loop-assembled shell variable, not a static manifest",
	"40-run-creds.sh/case_run_creds_01_isolation":                         "Job description embeds a shell one-liner with escaped quotes that is not valid YAML flow",
	"39-agent-hosts.sh/case_hosts_02_three_jobs_two_sessions_all_engines": "the engine part of the Agent is inserted by a shell function",
}

// intentionalCrdFields is the short list of manifest documents that
// deliberately reference spec/status fields the CRD no longer has, to assert
// the structural schema silently drops them. Such a document must not be field
// checked; it is counted as passed over with the reason in the code. Keyed by
// "<basename>/<function>".
var intentionalCrdFields = map[string]string{
	"01-crds.sh/case_crds_11_team_defaults_pruned":           "intentional pruning test: applies a Team whose removed fields (spec.suspend, spec.defaults, spec.a2a.maxMessageBytes, spec.a2a.rateLimit) are silently dropped by the structural schema",
	"19-hindsight-bank.sh/case_hindsight_01_bank_resolution": "intentional pruning test: applies a Job whose removed field (spec.hindsight.bank) is silently dropped by the structural schema and asserted absent",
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
	if s.free[p] {
		// p is itself a free-form node (x-kubernetes-preserve-unknown-fields or
		// additionalProperties); everything at or below it is allowed.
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

// partsText reconstructs the literal text of a sequence of word parts, placing
// the placeholder "VALUE" where the source had a parameter expansion, command
// substitution or other dynamic part, so the result can be parsed as YAML. It
// mirrors how the harness substitutes shell variables when it renders a
// manifest. Quoted words are decoded (a Double-quoted or Single-quoted part
// recurses into its own parts), so a patch passed as a quoted JSON object is
// reconstructed as that JSON rather than flattened to a placeholder.
func partsText(parts []syntax.WordPart) string {
	var b strings.Builder
	writeParts(&b, parts)
	return b.String()
}

func writeParts(b *strings.Builder, parts []syntax.WordPart) {
	for _, part := range parts {
		switch p := part.(type) {
		case *syntax.Lit:
			b.WriteString(p.Value)
		case *syntax.SglQuoted:
			b.WriteString(p.Value)
		case *syntax.DblQuoted:
			var inner strings.Builder
			writeParts(&inner, p.Parts)
			b.WriteString(unescapeDouble(inner.String()))
		default:
			// Parameter expansion, command substitution, arithmetic, ...
			b.WriteString("VALUE")
		}
	}
}

// unescapeDouble undoes the escapes of a double-quoted string, so a patch
// argument such as "{\"spec\":...}" reconstructs to the JSON the shell would
// produce ({"spec":...}). Command substitutions are already "VALUE" placeholders.
func unescapeDouble(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == '\\' && i+1 < len(s) {
			n := s[i+1]
			if n == '"' || n == '\\' || n == '$' || n == '`' {
				b.WriteByte(n)
				i++
				continue
			}
		}
		b.WriteByte(c)
	}
	return b.String()
}

// heredocText reconstructs the text of a heredoc redirect the same way.
func heredocText(raw []byte, rd *syntax.Redirect) string {
	if rd.Hdoc == nil {
		return ""
	}
	return partsText(rd.Hdoc.Parts)
}

// wordPlain returns the reconstructed text of a word (parameter expansions
// replaced by "VALUE"), stripped of surrounding quotes.
func wordPlain(w *syntax.Word) string {
	return partsText(w.Parts)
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

// unparseable records a document or patch that could not be parsed as YAML. It
// always counts toward the passed-over share; when it is on the allow-list it
// carries a reason and no finding, otherwise it is a yaml-parse finding.
func unparseable(rep *Report, counts *crdCounts, file, key, note, raw string) {
	counts.passedOver++
	if _, ok := unparseableAllow[key]; ok {
		return
	}
	first := strings.TrimSpace(strings.SplitN(raw, "\n", 2)[0])
	if len(first) > 60 {
		first = first[:60]
	}
	rep.Add(file, "yaml-parse", fmt.Sprintf("%s is not parseable YAML (starts with %q); it is not on the allow-list", note, first))
}

// checkDocOne parses one YAML document and validates every spec/status field
// against the schema of its kind.
func checkDocOne(rep *Report, counts *crdCounts, file, key, note string, schemas map[string]*crdSchema, doc []byte) {
	counts.docs++
	var obj map[string]interface{}
	if err := yaml.Unmarshal(doc, &obj); err != nil || obj == nil {
		unparseable(rep, counts, file, key, note, string(doc))
		return
	}
	apiVersion, _ := obj["apiVersion"].(string)
	kind, _ := obj["kind"].(string)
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
	if _, ok := intentionalCrdFields[key]; ok {
		// The document deliberately references removed fields to prove the
		// structural schema drops them; skip field validation but count it as
		// passed over so the share stays bounded.
		counts.passedOver++
		return
	}
	var paths []string
	if spec, ok := obj["spec"]; ok {
		flattenMap(spec, "spec", &paths)
	}
	if status, ok := obj["status"]; ok {
		flattenMap(status, "status", &paths)
	}
	for _, p := range paths {
		if !sch.validPath(p) {
			rep.Add(file, "crd-field", fmt.Sprintf("%s field %q does not exist in the %s CRD", note, p, sch.plural))
		}
	}
}

// checkDocs splits a heredoc body into its YAML documents (separated by "---")
// and checks each on its own.
func checkDocs(rep *Report, counts *crdCounts, file, key, note string, schemas map[string]*crdSchema, raw string) {
	if strings.TrimSpace(raw) == "" {
		return
	}
	r := apimachyaml.NewYAMLReader(bufio.NewReader(strings.NewReader(raw)))
	checked := 0
	for {
		doc, err := r.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			// The body could not even be split into documents; treat the whole
			// body as a single unparseable document.
			if checked == 0 {
				unparseable(rep, counts, file, key, note, raw)
			}
			return
		}
		if strings.TrimSpace(string(doc)) == "" {
			continue
		}
		checked++
		checkDocOne(rep, counts, file, key, note, schemas, doc)
	}
}

// jsonPatchPathToField converts a JSON-patch pointer such as
// "/spec/containers/0/name" into the checker's "spec.containers[].name"
// convention. It returns "" for pointers that do not start with /spec or
// /status.
func jsonPatchPathToField(p string) string {
	if !strings.HasPrefix(p, "/spec") && !strings.HasPrefix(p, "/status") {
		return ""
	}
	parts := strings.Split(strings.TrimPrefix(p, "/"), "/")
	var b []string
	for _, seg := range parts {
		if seg == "" {
			continue
		}
		allDigit := seg != ""
		for _, r := range seg {
			if r < '0' || r > '9' {
				allDigit = false
				break
			}
		}
		if allDigit {
			b = append(b, "[]")
		} else {
			b = append(b, seg)
		}
	}
	return strings.Join(b, ".")
}

// checkPatch validates a patch against the schema of the resource it patches.
// A merge patch (JSON object) is checked like a manifest with a known kind; a
// JSON patch (a list of {op,path}) has its path pointers checked.
func checkPatch(rep *Report, counts *crdCounts, file, key, note, plural string, raw string, schemas map[string]*crdSchema) {
	sch := schemas[plural]
	if sch == nil {
		return // not a kubeadp CRD (secret, configmap, node, ...)
	}
	var val interface{}
	if err := yaml.Unmarshal([]byte(raw), &val); err != nil {
		unparseable(rep, counts, file, key, note, raw)
		return
	}
	counts.patches++
	switch v := val.(type) {
	case map[string]interface{}:
		var paths []string
		if spec, ok := v["spec"]; ok {
			flattenMap(spec, "spec", &paths)
		}
		if status, ok := v["status"]; ok {
			flattenMap(status, "status", &paths)
		}
		for _, p := range paths {
			if !sch.validPath(p) {
				rep.Add(file, "crd-field", fmt.Sprintf("%s field %q does not exist in the %s CRD", note, p, plural))
			}
		}
	case []interface{}:
		for _, item := range v {
			m, ok := item.(map[string]interface{})
			if !ok {
				continue
			}
			ptr, _ := m["path"].(string)
			p := jsonPatchPathToField(ptr)
			if p == "" || sch.validPath(p) {
				continue
			}
			rep.Add(file, "crd-field", fmt.Sprintf("%s json-patch path %q does not exist in the %s CRD", note, ptr, plural))
		}
	}
}

// pluralOf strips a trailing ".kubeadp.io" from a resource type name.
func pluralOf(s string) string {
	return strings.TrimSuffix(s, ".kubeadp.io")
}

// ceKubectl reports whether a call's command is kubectl or the harness kctl.
func ceKubectl(ce *syntax.CallExpr) bool {
	if len(ce.Args) == 0 {
		return false
	}
	return ce.Args[0].Lit() == "kubectl" || ce.Args[0].Lit() == "kctl"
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
func checkJSONPath(rep *Report, counts *crdCounts, file string, schemas map[string]*crdSchema, ce *syntax.CallExpr, expr string) {
	counts.jsonpaths++
	plural := ""
	for i, w := range ce.Args {
		l := w.Lit()
		if l == "get" || l == "patch" {
			if i+1 < len(ce.Args) {
				plural = pluralOf(ce.Args[i+1].Lit())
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

// checkPatchesOf inspects a kubectl/kctl call for patch subcommands (-p,
// --patch, --patch=, -p=) and validates each against the resource type named
// right after the "patch" subcommand.
func checkPatchesOf(rep *Report, counts *crdCounts, file string, schemas map[string]*crdSchema, ce *syntax.CallExpr, raw []byte) {
	plural := ""
	var vals []string
	for i := 1; i < len(ce.Args); i++ {
		a := ce.Args[i].Lit()
		switch {
		case a == "patch" && i+1 < len(ce.Args):
			plural = pluralOf(ce.Args[i+1].Lit())
		case (a == "-p" || a == "--patch") && i+1 < len(ce.Args):
			vals = append(vals, wordPlain(ce.Args[i+1]))
		case strings.HasPrefix(a, "-p="):
			vals = append(vals, strings.TrimPrefix(a, "-p="))
		case strings.HasPrefix(a, "--patch="):
			vals = append(vals, strings.TrimPrefix(a, "--patch="))
		}
	}
	if plural == "" || len(vals) == 0 {
		return
	}
	for _, v := range vals {
		checkPatch(rep, counts, file, filepath.Base(file)+":"+strconv.Itoa(int(ce.Pos().Line())), "patch", plural, v, schemas)
	}
}

// CheckCRDFields validates part (c): manifest, patch and jsonpath fields.
func CheckCRDFields(root string) (*Report, error) {
	rep := &Report{}
	CRDCounts = crdCounts{}
	schemas, err := loadCRDs(root)
	if err != nil {
		return nil, err
	}
	for _, path := range CasePaths(root) {
		f, raw, err := parseBash(path)
		if err != nil {
			continue
		}
		// The top-level function around the current node: it names a document
		// for the lists above and, unlike a line number, survives edits.
		var fn string
		var fnEnd uint
		syntax.Walk(f, func(n syntax.Node) bool {
			switch st := n.(type) {
			case *syntax.FuncDecl:
				if st.Pos().Offset() >= fnEnd {
					fn, fnEnd = st.Name.Value, st.End().Offset()
				}
			case *syntax.Stmt:
				for _, rd := range st.Redirs {
					if rd.Op == syntax.Hdoc || rd.Op == syntax.DashHdoc {
						text := heredocText(raw, rd)
						if !manifestLine.MatchString(text) {
							continue // a script or a configuration file, no manifest
						}
						key := filepath.Base(path) + "/" + fn
						note := "document at line " + strconv.Itoa(int(rd.Pos().Line()))
						checkDocs(rep, &CRDCounts, path, key, note, schemas, text)
					}
				}
			case *syntax.CallExpr:
				kubectl := ceKubectl(st)
				for _, w := range st.Args {
					if js := jsonpathRaw(w.Lit()); js != "" {
						checkJSONPath(rep, &CRDCounts, path, schemas, st, js)
					}
				}
				if kubectl {
					checkPatchesOf(rep, &CRDCounts, path, schemas, st, raw)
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
