// Copyright Contributors to the kubeadp project

package v1alpha1

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/yaml"
)

// durationPattern is the kubebuilder validation pattern shared by every
// metav1.Duration field. The leading empty alternative lets an optional field
// be explicitly set to "" without rejection (a zero Go duration would
// otherwise marshal to "0s", so optional pointer fields are normally absent).
const durationPattern = `^(|[0-9]+(\.[0-9]+)?(ns|us|µs|ms|s|m|h))+$`

// durationPatternRequired is the pattern for a required metav1.Duration field
// (the field is mandatory, so the empty alternative is not allowed).
const durationPatternRequired = `^([0-9]+(\.[0-9]+)?(ns|us|µs|ms|s|m|h))+$`

// durationFields maps every metav1.Duration-backed field to the CRD file it
// lives in (relative to charts/kubeadp/crds) and its JSON path. The source
// walk in TestNoUnguardedDurationFields fails when a new metav1.Duration
// appears, so this list must be kept in sync.
var durationFields = []struct {
	file     string // CRD file name in charts/kubeadp/crds
	path     string // JSON path of the field within the spec schema
	required bool   // true when the field is mandatory (no empty string allowed)
}{
	{file: "kubeadp.io_agents.yaml", path: "standby.idleTimeout", required: true},
	{file: "kubeadp.io_agents.yaml", path: "contexts.items.git.sync.interval"},
	{file: "kubeadp.io_agents.yaml", path: "quota.provider.staleAfter"},
	{file: "kubeadp.io_agents.yaml", path: "quota.provider.minRefreshInterval"},
	{file: "kubeadp.io_agenttemplates.yaml", path: "contexts.items.git.sync.interval"},
	{file: "kubeadp.io_jobs.yaml", path: "contexts.items.git.sync.interval"},
	{file: "kubeadp.io_jobs.yaml", path: "timeout"},
	{file: "kubeadp.io_jobs.yaml", path: "printTimeout"},
	{file: "kubeadp.io_jobs.yaml", path: "maxRuntime"},
	{file: "kubeadp.io_projects.yaml", path: "externalSecrets.items.refreshInterval"},
	{file: "kubeadp.io_registries.yaml", path: "checkInterval"},
	{file: "kubeadp.io_a2apolicies.yaml", path: "rules.items.ttl"},
}

// TestDurationFieldsHaveSchemaPattern loads every generated CRD YAML under
// charts/kubeadp/crds and asserts that each metav1.Duration-backed field has
// the duration string pattern in its schema, so the API server rejects a bad
// value before the controller's informer ever sees it.
func TestDurationFieldsHaveSchemaPattern(t *testing.T) {
	crdDir := filepath.Join("..", "..", "charts", "kubeadp", "crds")
	schemas := map[string]any{}
	for _, df := range durationFields {
		if _, ok := schemas[df.file]; !ok {
			schemas[df.file] = loadCRDSchema(t, filepath.Join(crdDir, df.file))
		}
		field := walkJSONPath(schemas[df.file], df.path)
		if field == nil {
			t.Errorf("%s: field %q not found in CRD schema", df.file, df.path)
			continue
		}
		props, _ := field.(map[string]any)
		if got, _ := props["type"].(string); got != "string" {
			t.Errorf("%s: field %q has schema type %q, want \"string\"", df.file, df.path, got)
		}
		got, _ := props["pattern"].(string)
		if got == "" {
			t.Errorf("%s: field %q has no schema pattern; a bad duration would be accepted by the API server", df.file, df.path)
			continue
		}
		want := durationPattern
		if df.required {
			want = durationPatternRequired
		}
		if got != want {
			t.Errorf("%s: field %q pattern %q differs from canonical %q", df.file, df.path, got, want)
		}
	}

	// sanity: the same asserts must pass against the copy shipped in deploy/crds
	deployDir := filepath.Join("..", "..", "deploy", "crds")
	for _, df := range durationFields {
		schema := loadCRDSchema(t, filepath.Join(deployDir, df.file))
		field := walkJSONPath(schema, df.path)
		if field == nil {
			t.Errorf("deploy/crds %s: field %q missing", df.file, df.path)
			continue
		}
		props, _ := field.(map[string]any)
		got, _ := props["pattern"].(string)
		want := durationPattern
		if df.required {
			want = durationPatternRequired
		}
		if got != want {
			t.Errorf("deploy/crds %s: field %q pattern %q != canonical", df.file, df.path, got)
		}
	}
}

// TestNoUnguardedDurationFields parses the API source with go/parser and fails
// when any struct field of type metav1.Duration lacks the
// +kubebuilder:validation:Type=string and +kubebuilder:validation:Pattern
// markers. This is the sentinel that a newly added duration field must be
// added to durationFields and the CRD regeneration must be run.
func TestNoUnguardedDurationFields(t *testing.T) {
	matches, err := filepath.Glob(filepath.Join("..", "..", "api", "v1alpha1", "*_types.go"))
	if err != nil {
		t.Fatalf("glob: %v", err)
	}
	durType := reflect.TypeOf(metav1.Duration{})
	unguarded := 0
	for _, file := range matches {
		fset := token.NewFileSet()
		f, err := parser.ParseFile(fset, file, nil, parser.ParseComments)
		if err != nil {
			t.Fatalf("parse %s: %v", file, err)
		}
		for _, decl := range f.Decls {
			g, ok := decl.(*ast.GenDecl)
			if !ok {
				continue
			}
			for _, spec := range g.Specs {
				ts, ok := spec.(*ast.TypeSpec)
				if !ok {
					continue
				}
				st, ok := ts.Type.(*ast.StructType)
				if !ok || st.Fields == nil {
					continue
				}
				for _, field := range st.Fields.List {
					if !isMetav1Duration(field.Type) {
						continue
					}
					// A metav1.Duration is imported from k8s.io/apimachinery; the
					// reflect check confirms the name (cheap and reliable enough).
					_ = durType
					if field.Doc == nil || !hasDurationValidationMarkers(field.Doc.Text()) {
						names := "?"
						if len(field.Names) > 0 {
							names = field.Names[0].Name
						}
						t.Errorf("%s: struct %s field %s is metav1.Duration without Type=string/Pattern markers; add them and register it in durationFields", filepath.Base(file), ts.Name.Name, names)
						unguarded++
					}
				}
			}
		}
	}
	if unguarded > 0 {
		t.Fatalf("%d metav1.Duration field(s) lack schema validation markers", unguarded)
	}
}

func isMetav1Duration(expr ast.Expr) bool {
	if star, ok := expr.(*ast.StarExpr); ok {
		expr = star.X
	}
	sel, ok := expr.(*ast.SelectorExpr)
	if !ok {
		return false
	}
	pkg, ok := sel.X.(*ast.Ident)
	if !ok {
		return false
	}
	if pkg.Name != "metav1" && pkg.Name != "meta_v1" {
		return false
	}
	return sel.Sel.Name == "Duration"
}

func hasDurationValidationMarkers(doc string) bool {
	return strings.Contains(doc, "+kubebuilder:validation:Type=string") &&
		strings.Contains(doc, "+kubebuilder:validation:Pattern")
}

func loadCRDSchema(t *testing.T, path string) any {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("failed to read CRD %s: %v", path, err)
	}
	var raw map[string]any
	if err := yaml.Unmarshal(data, &raw); err != nil {
		t.Fatalf("failed to parse CRD YAML %s: %v", path, err)
	}
	spec, _ := raw["spec"].(map[string]any)
	versions, _ := spec["versions"].([]any)
	if len(versions) == 0 {
		t.Fatalf("CRD %s has no versions", path)
	}
	ver, _ := versions[0].(map[string]any)
	schema, _ := ver["schema"].(map[string]any)
	root, _ := schema["openAPIV3Schema"].(map[string]any)
	props, _ := root["properties"].(map[string]any)
	return props["spec"]
}

// walkJSONPath drills into the spec schema following a dotted JSON path.
// Path segments that denote list items use the implicit .items[].properties
// indirection, so callers pass e.g. "contexts.items.sync.interval".
func walkJSONPath(node any, path string) any {
	cur := node
	parts := strings.Split(path, ".")
	for i := 0; i < len(parts); i++ {
		part := parts[i]
		props, ok := cur.(map[string]any)
		if !ok {
			return nil
		}
		if part == "items" {
			// Drills through an array schema: the next segment is a direct
			// property of the item schema (not another .properties hop).
			inner, ok := props["items"].(map[string]any)
			if !ok {
				return nil
			}
			itemProps, ok := inner["properties"].(map[string]any)
			if !ok {
				return nil
			}
			if i+1 >= len(parts) {
				return itemProps
			}
			cur = itemProps[parts[i+1]]
			i++
			continue
		}
		props, ok = props["properties"].(map[string]any)
		if !ok {
			return nil
		}
		cur = props[part]
	}
	return cur
}

func TestDurationPatternRegexBehavior(t *testing.T) {
	optRe := regexp.MustCompile(durationPattern)
	reqRe := regexp.MustCompile(durationPatternRequired)

	for _, valid := range []string{"30m", "1h", "1h30m", "2.5s", "500ms", "100us", "100µs", "10ns"} {
		if !optRe.MatchString(valid) {
			t.Errorf("optional durationPattern should accept %q", valid)
		}
		if !reqRe.MatchString(valid) {
			t.Errorf("required durationPatternRequired should accept %q", valid)
		}
	}
	if !optRe.MatchString("") {
		t.Errorf("optional durationPattern should accept empty string")
	}
	if reqRe.MatchString("") {
		t.Errorf("required durationPatternRequired must reject empty string")
	}
	for _, invalid := range []string{"30msms", "1hh", "notaduration", "-5m", "10d", "30"} {
		if optRe.MatchString(invalid) {
			t.Errorf("optional durationPattern must reject %q", invalid)
		}
		if reqRe.MatchString(invalid) {
			t.Errorf("required durationPatternRequired must reject %q", invalid)
		}
	}
}
