// Copyright Contributors to the kubeadp project

package controller

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"testing"

	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	k8sruntime "k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/intstr"
	"sigs.k8s.io/yaml"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
)

// The CRDs under charts/kubeadp/crds and deploy/crds are generated artifacts.
// A merge can leave a file unparsable, drift one copy from the other, or
// desynchronize a schema from the Go types without any other gate noticing,
// so this test:
//
//  1. strict-parses every CRD YAML into the apiextensions/v1 types (unknown
//     keys at any depth, and duplicate keys, fail),
//  2. requires both copies of every kind to be identical,
//  3. cross-checks the spec and status schemas against the Go types in
//     api/v1alpha1: every JSON field of the type must exist in the schema and
//     the schema must not have a field the type does not have. The walk
//     follows embedded structs (with the standard promotion rules), slices,
//     maps and pointers through the kubeadp types and recurses into the
//     embedded core/v1 types (corev1.PodSpec, ...); open fields declared with
//     +kubebuilder:pruning:PreserveUnknownFields (*runtime.RawExtension) are
//     skipped on both sides.
//
// The walk stops at types the schemas do not render as property-bearing
// objects: metav1.ObjectMeta (`metadata: {type: object}`) and a small set of
// Kubernetes types rendered via a custom MarshalJSON (metav1.Time/Duration,
// resource.Quantity, intstr.IntOrString), whose Go struct fields must not be
// expected in the schema.

func crdTestRoot(t *testing.T) string {
	t.Helper()
	_, thisFile, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("cannot determine test file location")
	}
	return filepath.Join(filepath.Dir(thisFile), "..", "..")
}

// crdTestDirs are the two directories holding one copy of every CRD.
func crdTestDirs() []string {
	return []string{
		filepath.Join("charts", "kubeadp", "crds"),
		filepath.Join("deploy", "crds"),
	}
}

// crdKindObjects maps every kubeadp.io kind to an instance of its Go root
// type in api/v1alpha1.
func crdKindObjects() map[string]any {
	return map[string]any{
		"Agent":         &kubeadpv1alpha1.Agent{},
		"AgentSession":  &kubeadpv1alpha1.AgentSession{},
		"AgentTemplate": &kubeadpv1alpha1.AgentTemplate{},
		"CronJob":       &kubeadpv1alpha1.CronJob{},
		"Job":           &kubeadpv1alpha1.Job{},
		"KubeadpConfig": &kubeadpv1alpha1.KubeadpConfig{},
		"Project":       &kubeadpv1alpha1.Project{},
	}
}

// TestCRDYAMLStrictlyParsable fails when any CRD file does not parse into the
// apiextensions/v1 CustomResourceDefinition without unknown keys. This is the
// guard against a broken (for example mis-indented) CRD file shipping
// silently.
func TestCRDYAMLStrictlyParsable(t *testing.T) {
	root := crdTestRoot(t)
	found := 0
	for _, rel := range crdTestDirs() {
		dir := filepath.Join(root, rel)
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatalf("reading %s: %v", dir, err)
		}
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(e.Name(), ".yaml") {
				continue
			}
			found++
			data, err := os.ReadFile(filepath.Join(dir, e.Name()))
			if err != nil {
				t.Fatalf("reading %s/%s: %v", dir, e.Name(), err)
			}
			var crd apiextensionsv1.CustomResourceDefinition
			if err := yaml.UnmarshalStrict(data, &crd); err != nil {
				t.Errorf("%s/%s: strict parse failed: %v", dir, e.Name(), err)
			}
		}
	}
	if found == 0 {
		t.Fatal("no CRD yaml files found in charts/kubeadp/crds or deploy/crds")
	}
}

// TestCRDChartAndDeployCopiesMatch fails when the chart copy and the deploy
// copy of a kind drift apart.
func TestCRDChartAndDeployCopiesMatch(t *testing.T) {
	root := crdTestRoot(t)
	chartDir := filepath.Join(root, "charts", "kubeadp", "crds")
	deployDir := filepath.Join(root, "deploy", "crds")

	chartEntries, err := os.ReadDir(chartDir)
	if err != nil {
		t.Fatalf("reading %s: %v", chartDir, err)
	}
	deployEntries, err := os.ReadDir(deployDir)
	if err != nil {
		t.Fatalf("reading %s: %v", deployDir, err)
	}
	chartNames := yamlNames(chartEntries)
	deployNames := yamlNames(deployEntries)
	for n := range chartNames {
		if !deployNames[n] {
			t.Errorf("CRD %s present in charts/kubeadp/crds but missing from deploy/crds", n)
		}
	}
	for n := range deployNames {
		if !chartNames[n] {
			t.Errorf("CRD %s present in deploy/crds but missing from charts/kubeadp/crds", n)
		}
	}
	for n := range chartNames {
		if !deployNames[n] {
			continue
		}
		a, errA := os.ReadFile(filepath.Join(chartDir, n))
		b, errB := os.ReadFile(filepath.Join(deployDir, n))
		if errA != nil || errB != nil {
			t.Errorf("reading CRD %s: charts: %v, deploy: %v", n, errA, errB)
			continue
		}
		if string(a) != string(b) {
			t.Errorf("CRD %s differs between charts/kubeadp/crds and deploy/crds", n)
		}
	}
}

func yamlNames(entries []os.DirEntry) map[string]bool {
	names := map[string]bool{}
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".yaml") {
			names[e.Name()] = true
		}
	}
	return names
}

// TestCRDSchemaMatchesGoTypes fails when the spec/status schema of any CRD
// version and the corresponding Go type in api/v1alpha1 disagree on their
// JSON fields (either direction).
func TestCRDSchemaMatchesGoTypes(t *testing.T) {
	root := crdTestRoot(t)
	objects := crdKindObjects()

	// kind -> version name -> root openAPIV3Schema
	schemas := map[string]map[string]*apiextensionsv1.JSONSchemaProps{}
	files, err := filepath.Glob(filepath.Join(root, "charts", "kubeadp", "crds", "*.yaml"))
	if err != nil {
		t.Fatalf("globbing CRDs: %v", err)
	}
	if len(files) == 0 {
		t.Fatal("no CRD files found in charts/kubeadp/crds")
	}
	sort.Strings(files)
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			t.Fatalf("reading %s: %v", f, err)
		}
		var crd apiextensionsv1.CustomResourceDefinition
		if err := yaml.UnmarshalStrict(data, &crd); err != nil {
			t.Fatalf("%s: strict parse failed: %v", f, err)
		}
		kind := crd.Spec.Names.Kind
		for _, v := range crd.Spec.Versions {
			if schemas[kind] == nil {
				schemas[kind] = map[string]*apiextensionsv1.JSONSchemaProps{}
			}
			schemas[kind][v.Name] = v.Schema.OpenAPIV3Schema
		}
	}

	for kind, obj := range objects {
		rootType := reflect.TypeOf(obj).Elem()
		versions, ok := schemas[kind]
		if !ok {
			t.Errorf("kind %s: no CRD with that kind found in charts/kubeadp/crds", kind)
			continue
		}
		for _, vname := range sortedKeys(versions) {
			label := fmt.Sprintf("%s %s", kind, vname)
			rootSchema := versions[vname]
			if rootSchema.Properties == nil {
				t.Errorf("%s: CRD root schema has no properties", label)
				continue
			}
			specSchema, ok := rootSchema.Properties["spec"]
			if !ok {
				t.Errorf("%s: CRD schema has no spec property", label)
				continue
			}
			specField, ok := rootType.FieldByName("Spec")
			if !ok {
				t.Errorf("%s: Go type has no Spec field", label)
				continue
			}
			crdschemaWalk(t, label, "spec", &specSchema, specField.Type)
			if statusSchema, ok := rootSchema.Properties["status"]; ok {
				statusField, ok := rootType.FieldByName("Status")
				if !ok {
					t.Errorf("%s: CRD schema has a status property but the Go type has no Status field", label)
				} else {
					crdschemaWalk(t, label, "status", &statusSchema, statusField.Type)
				}
			}
		}
	}
}

// crdschemaWalk cross-checks one schema node (spec or status) against one Go
// struct type, recursively.
func crdschemaWalk(t *testing.T, label, section string, schema *apiextensionsv1.JSONSchemaProps, tType reflect.Type) {
	t.Helper()
	if tType.Kind() != reflect.Struct {
		return
	}
	root := newFieldNode(tType)
	root.structish = true
	expandFields(root, tType)

	// Type -> schema: every JSON field must exist in the schema (open
	// RawExtension fields excepted).
	var checkType func(n *fieldNode, s *apiextensionsv1.JSONSchemaProps, path []string)
	checkType = func(n *fieldNode, s *apiextensionsv1.JSONSchemaProps, path []string) {
		if n == nil || !n.structish || n.raw {
			return
		}
		for _, name := range sortedKeys(n.children) {
			c := n.children[name]
			if c.raw {
				continue
			}
			childPath := append(append([]string{}, path...), name)
			p := joinPath(childPath)
			if s == nil {
				t.Errorf("%s %s: Go field %s has no schema entry", label, section, p)
				continue
			}
			sub, ok := s.Properties[name]
			if !ok {
				t.Errorf("%s %s: Go field %s has no schema entry", label, section, p)
				continue
			}
			if c.mapValue {
				if sub.AdditionalProperties == nil || sub.AdditionalProperties.Schema == nil {
					t.Errorf("%s %s: Go field %s (map) has no additionalProperties in the schema", label, section, p)
					continue
				}
				checkType(c, sub.AdditionalProperties.Schema, childPath)
				continue
			}
			if c.array {
				if sub.Items == nil || sub.Items.Schema == nil {
					t.Errorf("%s %s: Go field %s (slice) has no items in the schema", label, section, p)
					continue
				}
				checkType(c, sub.Items.Schema, childPath)
				continue
			}
			checkType(c, &sub, childPath)
		}
	}
	checkType(root, schema, nil)

	// Schema -> type: every property must exist in the Go type.
	var checkSchema func(s *apiextensionsv1.JSONSchemaProps, node *fieldNode, path []string)
	checkSchema = func(s *apiextensionsv1.JSONSchemaProps, node *fieldNode, path []string) {
		if s == nil || node == nil || !node.structish {
			return
		}
		for _, name := range sortedPropNames(s) {
			child := node.children[name]
			if child == nil {
				t.Errorf("%s %s: schema field %s has no Go field", label, section, joinPath(append(append([]string{}, path...), name)))
				continue
			}
			if child.raw || opaqueK8sTypes[child.t] {
				continue
			}
			if child.mapValue {
				sub, ok := s.Properties[name]
				if !ok || sub.AdditionalProperties == nil || sub.AdditionalProperties.Schema == nil {
					continue
				}
				checkSchema(sub.AdditionalProperties.Schema, child, append(append([]string{}, path...), name))
				continue
			}
			if child.array {
				sub, ok := s.Properties[name]
				if !ok || sub.Items == nil || sub.Items.Schema == nil {
					continue
				}
				checkSchema(sub.Items.Schema, child, append(append([]string{}, path...), name))
				continue
			}
			sub := s.Properties[name]
			checkSchema(&sub, child, append(append([]string{}, path...), name))
		}
	}
	checkSchema(schema, root, nil)
}

// fieldNode is one node of the JSON field tree of a Go type: the struct type
// itself, its JSON-visible direct children, and flags.
type fieldNode struct {
	t         reflect.Type
	raw       bool // *runtime.RawExtension (open, schemaless field)
	structish bool // struct, slice of struct, or map of struct values
	array     bool // field is a slice; the schema's struct properties live under items
	mapValue  bool // children are the fields of the map's value type
	children  map[string]*fieldNode
}

func newFieldNode(tType reflect.Type) *fieldNode {
	return &fieldNode{t: tType, children: map[string]*fieldNode{}}
}

// expandFields adds the JSON-visible fields of tType to node.children,
// following the encoding/json rules for embedded structs (anonymous struct
// fields promote their children into the parent; a `json:",inline"` tag does
// the same). Struct values, slices of structs and maps of struct values
// recurse.
func expandFields(node *fieldNode, tType reflect.Type) {
	tType = deref(tType)
	if tType.Kind() != reflect.Struct {
		return
	}
	for i := 0; i < tType.NumField(); i++ {
		field := tType.Field(i)
		if !field.IsExported() {
			continue
		}
		tag := field.Tag.Get("json")
		name, hasName := "", false
		if tag == "" {
			name, hasName = field.Name, true
		} else if n := strings.Split(tag, ",")[0]; n != "" && n != "-" {
			name, hasName = n, true
		}
		isInline := tag == ",inline"
		if !hasName && !(field.Anonymous || isInline) {
			continue
		}
		ftype := field.Type
		isSlice := ftype.Kind() == reflect.Slice
		if isSlice {
			ftype = ftype.Elem()
		}
		ftype = deref(ftype)
		if ftype.Kind() == reflect.Struct {
			if isRawExtensionType(ftype) {
				if hasName {
					node.children[name] = &fieldNode{t: ftype, raw: true, structish: true}
				}
				continue
			}
			opaque := opaqueK8sTypes[ftype]
			if !hasName || isInline {
				// Promoted (embedded or inline): expand into this node.
				// Opaque types have no schema children, so stop here.
				if !opaque {
					expandFields(node, ftype)
				}
				continue
			}
			child := &fieldNode{t: ftype, structish: true, array: isSlice, children: map[string]*fieldNode{}}
			if !opaque {
				expandFields(child, ftype)
			}
			node.children[name] = child
			continue
		}
		if ftype.Kind() == reflect.Map && hasName {
			if val := deref(ftype.Elem()); val.Kind() == reflect.Struct {
				child := &fieldNode{t: val, structish: true, mapValue: true, children: map[string]*fieldNode{}}
				if !opaqueK8sTypes[val] {
					expandFields(child, val)
				}
				node.children[name] = child
			} else {
				node.children[name] = &fieldNode{t: ftype}
			}
			continue
		}
		if hasName {
			node.children[name] = &fieldNode{t: ftype}
		}
	}
}

// opaqueK8sTypes are Kubernetes types the schemas do not render as
// property-bearing objects (the walk stops at them): ObjectMeta is
// `metadata: {type: object}`, Duration is a single formatted string, Time is
// a date-time string, Quantity is an int-or-string and IntOrString is a
// oneOf — all via bespoke MarshalJSON, so their Go struct fields must not be
// expected in the schema.
var opaqueK8sTypes = map[reflect.Type]bool{
	reflect.TypeOf(metav1.ObjectMeta{}):  true,
	reflect.TypeOf(metav1.Duration{}):    true,
	reflect.TypeOf(metav1.Time{}):        true,
	reflect.TypeOf(resource.Quantity{}):  true,
	reflect.TypeOf(intstr.IntOrString{}): true,
}

// isRawExtensionType reports whether t is *runtime.RawExtension or
// runtime.RawExtension.
func isRawExtensionType(t reflect.Type) bool {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	return t == reflect.TypeOf(k8sruntime.RawExtension{})
}

func sortedPropNames(schema *apiextensionsv1.JSONSchemaProps) []string {
	if schema == nil {
		return nil
	}
	names := make([]string, 0, len(schema.Properties))
	for n := range schema.Properties {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func joinPath(path []string) string {
	return strings.Join(path, ".")
}

func deref(tType reflect.Type) reflect.Type {
	for tType.Kind() == reflect.Pointer {
		tType = tType.Elem()
	}
	return tType
}

// The API server refuses the whole status of a Job when the agent reports a
// state the schema does not list, so the two lists must not drift apart.
func TestJobSchemaListsEveryStateOfTheAgent(t *testing.T) {
	root := filepath.Join("..", "..")
	source, err := os.ReadFile(filepath.Join(root, "src", "kubeadp-agent", "src", "core", "job.rs"))
	if err != nil {
		t.Fatal(err)
	}
	states := regexp.MustCompile(`JobStatus::\w+ => "([a-z-]+)"`).FindAllSubmatch(source, -1)
	if len(states) < 9 {
		t.Fatalf("found only %d states in job.rs", len(states))
	}
	raw, err := os.ReadFile(filepath.Join(root, "deploy", "crds", "kubeadp.io_jobs.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	var crd apiextensionsv1.CustomResourceDefinition
	if err := yaml.UnmarshalStrict(raw, &crd); err != nil {
		t.Fatal(err)
	}
	worker := crd.Spec.Versions[0].Schema.OpenAPIV3Schema.Properties["status"].Properties["worker"]
	listed := map[string]bool{}
	for _, v := range worker.Properties["status"].Enum {
		listed[strings.Trim(string(v.Raw), `"`)] = true
	}
	for _, state := range states {
		if !listed[string(state[1])] {
			t.Errorf("the agent reports %q, status.worker.status does not allow it", state[1])
		}
	}
}
