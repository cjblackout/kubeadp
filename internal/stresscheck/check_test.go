// Copyright Contributors to the kubeadp project

package stresscheck

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

// Print writes the findings to stdout. It lives in this test file rather than
// in the package proper because the product logging guard forbids direct
// stdout printing from non-test files.
func (r *Report) Print() {
	for _, f := range r.Items {
		fmt.Printf("%s: [%s] %s\n", f.File, f.Kind, f.Msg)
	}
}

// writeScratch creates a minimal stress-suite layout under dir and returns its
// path. harness/pkg provides a helper/run/cleanup file set, cases holds case
// file contents keyed by file name.
func writeScratch(t *testing.T, cases map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	mk := func(rel, content string) {
		p := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatalf("write: %v", err)
		}
	}
	mk("tests/stress/lib/common.sh", "helper_yes() { return 0; }\npoll_until() { return 0; }\nassert_http_status() { return 0; }\nassert_http_in() { return 0; }\n")
	mk("tests/stress/run.sh", "run_one_case() { return 0; }\n")
	mk("tests/lib/all.sh", "cleanup_run() { return 0; }\n")
	for name, content := range cases {
		mk(filepath.Join("tests/stress/cases", name), content)
	}
	return dir
}

const goodCase = `# a good case
case_good_01_ok() {
  cleanup_run
  helper_yes
  local_result=ok
  poll_until 5 1 "check" helper_yes || return 1
  assert_http_status "200"
}
`

func TestCheckFunctions_Good(t *testing.T) {
	root := writeScratch(t, map[string]string{"01-good.sh": goodCase})
	rep, err := CheckFunctions(root)
	if err != nil {
		t.Fatalf("CheckFunctions: %v", err)
	}
	if n := len(rep.Items); n != 0 {
		t.Fatalf("expected no findings, got %d: %v", n, rep.Items)
	}
}

func TestCheckFunctions_Parse(t *testing.T) {
	root := writeScratch(t, map[string]string{"01-bad.sh": "case_bad_01() {\n  if [[ ; then\n}\n"})
	rep, err := CheckFunctions(root)
	if err != nil {
		t.Fatalf("CheckFunctions: %v", err)
	}
	if n := len(rep.ByKind("parse")); n == 0 {
		t.Fatalf("expected a parse finding, got %v", rep.Items)
	}
}

func TestCheckFunctions_DupFunc(t *testing.T) {
	cases := map[string]string{
		"01-a.sh": "# x\ncase_dup_01() {\n  helper_yes\n}\n",
		"02-b.sh": "case_dup_01() {\n  helper_yes\n}\n",
	}
	root := writeScratch(t, cases)
	rep, err := CheckFunctions(root)
	if err != nil {
		t.Fatalf("CheckFunctions: %v", err)
	}
	if n := len(rep.ByKind("dup-func")); n == 0 {
		t.Fatalf("expected a dup-func finding, got %v", rep.Items)
	}
}

func TestCheckFunctions_UnselectedCase(t *testing.T) {
	root := writeScratch(t, map[string]string{"01-x.sh": "  case_odd_01() {\n  helper_yes\n}\n"})
	rep, err := CheckFunctions(root)
	if err != nil {
		t.Fatalf("CheckFunctions: %v", err)
	}
	if n := len(rep.ByKind("unselected-case")); n == 0 {
		t.Fatalf("expected an unselected-case finding, got %v", rep.Items)
	}
}

func TestCheckFunctions_UndefinedFunc(t *testing.T) {
	root := writeScratch(t, map[string]string{"01-x.sh": "# x\ncase_undef_01() {\n  missing_helper_xyz\n}\n"})
	rep, err := CheckFunctions(root)
	if err != nil {
		t.Fatalf("CheckFunctions: %v", err)
	}
	if n := len(rep.ByKind("undefined-func")); n == 0 {
		t.Fatalf("expected an undefined-func finding, got %v", rep.Items)
	}
}

// TestCheckFunctions_Repo runs the function check over the real suite and
// fails if any case still references a helper that does not exist, is
// duplicated, unselectable, or does not parse.
func TestCheckFunctions_Repo(t *testing.T) {
	root := RepoRoot()
	if root == "" {
		t.Fatal("repository root not found")
	}
	rep, err := CheckFunctions(root)
	if err != nil {
		t.Fatalf("CheckFunctions: %v", err)
	}
	ok := true
	for _, f := range rep.Items {
		switch f.Kind {
		case "parse", "dup-func", "unselected-case", "undefined-func":
			ok = false
		}
	}
	if !ok {
		rep.Print()
		t.Fatalf("function check found %d problems in the real suite", len(rep.Items))
	}
}

func TestCheckRoutes_Good(t *testing.T) {
	root := writeScratch(t, map[string]string{"01-r.sh": "# x\ncase_route_01() {\n  rest_call admin GET \"/api/v1/namespaces/${STRESS_NS}/jobs\"\n}\n"})
	rep, err := CheckRoutes(root)
	if err != nil {
		t.Fatalf("CheckRoutes: %v", err)
	}
	if n := len(rep.Items); n != 0 {
		t.Fatalf("expected no route findings, got %v", rep.Items)
	}
}

func TestCheckRoutes_Bad(t *testing.T) {
	root := writeScratch(t, map[string]string{"01-r.sh": "# x\ncase_route_01() {\n  rest_call admin GET \"/api/v1/definitely/no/such/route\"\n}\n"})
	rep, err := CheckRoutes(root)
	if err != nil {
		t.Fatalf("CheckRoutes: %v", err)
	}
	if n := len(rep.ByKind("route")); n == 0 {
		t.Fatalf("expected a route finding, got %v", rep.Items)
	}
}

// TestCheckRoutes_Repo runs the route check over the real suite.
func TestCheckRoutes_Repo(t *testing.T) {
	root := RepoRoot()
	if root == "" {
		t.Fatal("repository root not found")
	}
	rep, err := CheckRoutes(root)
	if err != nil {
		t.Fatalf("CheckRoutes: %v", err)
	}
	for _, f := range rep.Items {
		if f.Kind == "route" {
			rep.Print()
			t.Fatalf("route check found %d problems in the real suite", len(rep.Items))
		}
	}
}

// writeScratchProd builds a scratch suite that also carries minimal product
// Go files (so CheckConditions has api/ and internal/ to check against).
func writeScratchProd(t *testing.T, cases map[string]string, product string) string {
	t.Helper()
	root := writeScratch(t, cases)
	api := filepath.Join(root, "api/v1alpha1", "doc.go")
	if err := os.MkdirAll(filepath.Dir(api), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(api, []byte("package v1alpha1\n"+product+"\n"), 0o644); err != nil {
		t.Fatalf("write api: %v", err)
	}
	intern := filepath.Join(root, "internal/controller", "doc.go")
	if err := os.MkdirAll(filepath.Dir(intern), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(intern, []byte("package controller\nconst TestOnly = `kubeadp.io/test-key`\n"), 0o644); err != nil {
		t.Fatalf("write internal: %v", err)
	}
	return root
}

func TestCheckConditions_Good(t *testing.T) {
	product := "\nconst Ready = \"Ready\"\nconst SomeKey = \"kubeadp.io/test-key\"\n"
	root := writeScratchProd(t, map[string]string{
		"01-c.sh": "# x\ncase_cond_01() {\n  assert_condition_live agent stress-worker ns Ready True\n  kubectl annotate agents.kubeadp.io a kubeadp.io/test-key=v\n}\n",
	}, product)
	rep, err := CheckConditions(root)
	if err != nil {
		t.Fatalf("CheckConditions: %v", err)
	}
	if n := len(rep.Items); n != 0 {
		t.Fatalf("expected no findings, got %v", rep.Items)
	}
}

func TestCheckConditions_Bad(t *testing.T) {
	product := "\nconst SomeKey = \"kubeadp.io/test-key\"\n"
	root := writeScratchProd(t, map[string]string{
		"01-c.sh": "# x\ncase_cond_01() {\n  assert_condition_live agent stress-worker ns NotARealType True\n  kubectl annotate agents.kubeadp.io a kubeadp.io/not-a-real-key=v\n}\n",
	}, product)
	rep, err := CheckConditions(root)
	if err != nil {
		t.Fatalf("CheckConditions: %v", err)
	}
	if n := len(rep.ByKind("condition")); n == 0 {
		t.Fatalf("expected a condition finding, got %v", rep.Items)
	}
	if n := len(rep.ByKind("annotation")); n == 0 {
		t.Fatalf("expected an annotation finding, got %v", rep.Items)
	}
}

// TestCheckConditions_Repo runs the condition/annotation check over the real
// suite. The absence assertions (e.g. MemoryBankResolved) are made with raw
// jsonpath filters and are not extracted, so no false positives are expected.
func TestCheckConditions_Repo(t *testing.T) {
	root := RepoRoot()
	if root == "" {
		t.Fatal("repository root not found")
	}
	rep, err := CheckConditions(root)
	if err != nil {
		t.Fatalf("CheckConditions: %v", err)
	}
	for _, f := range rep.Items {
		if f.Kind == "condition" || f.Kind == "annotation" {
			rep.Print()
			t.Fatalf("condition check found %d problems in the real suite", len(rep.Items))
		}
	}
}

func TestCheckSilentSkips_Good(t *testing.T) {
	cases := map[string]string{
		"01-s.sh": "# a\ncase_ok_01() {\n  assert_http_status \"200\"\n  return 0\n}\n",
		"02-s.sh": "# a\ncase_ok_02() {\n  if [ \"$STRESS_DRY_RUN\" = 1 ]; then return 0; fi\n  assert_http_status \"200\"\n}\n",
		"03-s.sh": "# a\ncase_ok_03() {\n  helper_yes\n  return 0\n}\n",
	}
	root := writeScratch(t, cases)
	rep, err := CheckSilentSkips(root)
	if err != nil {
		t.Fatalf("CheckSilentSkips: %v", err)
	}
	if n := len(rep.Items); n != 0 {
		t.Fatalf("expected no silent-skip findings, got %v", rep.Items)
	}
}

func TestCheckSilentSkips_Bad(t *testing.T) {
	root := writeScratch(t, map[string]string{"01-s.sh": "# a\ncase_skip_01() {\n  return 0\n  assert_http_status \"200\"\n}\n"})
	rep, err := CheckSilentSkips(root)
	if err != nil {
		t.Fatalf("CheckSilentSkips: %v", err)
	}
	if n := len(rep.ByKind("silent-skip")); n == 0 {
		t.Fatalf("expected a silent-skip finding, got %v", rep.Items)
	}
}

func TestCheckSilentSkips_NoAssert(t *testing.T) {
	root := writeScratch(t, map[string]string{"01-s.sh": "# a\ncase_noassert_01() {\n  :\n}\n"})
	rep, err := CheckSilentSkips(root)
	if err != nil {
		t.Fatalf("CheckSilentSkips: %v", err)
	}
	if n := len(rep.ByKind("silent-skip")); n == 0 {
		t.Fatalf("expected a silent-skip finding for a case that asserts nothing, got %v", rep.Items)
	}
}

// TestCheckSilentSkips_Repo runs the silent-skip check over the real suite.
func TestCheckSilentSkips_Repo(t *testing.T) {
	root := RepoRoot()
	if root == "" {
		t.Fatal("repository root not found")
	}
	rep, err := CheckSilentSkips(root)
	if err != nil {
		t.Fatalf("CheckSilentSkips: %v", err)
	}
	for _, f := range rep.Items {
		if f.Kind == "silent-skip" {
			rep.Print()
			t.Fatalf("silent-skip check found %d problems in the real suite", len(rep.Items))
		}
	}
}

const crdYAML = `apiVersion: apiextensions.k8s.io/v1
kind: CustomResourceDefinition
metadata:
  name: examples.kubeadp.io
spec:
  group: kubeadp.io
  names:
    kind: Example
    plural: examples
  versions:
  - name: v1alpha1
    served: true
    storage: true
    schema:
      openAPIV3Schema:
        type: object
        properties:
          spec:
            type: object
            properties:
              displayName: {type: string}
          status:
            type: object
            properties:
              phase: {type: string}
`

// writeScratchCRD builds the scratch layout plus a deploy/crds directory with a
// minimal kubeadp CustomResourceDefinition.
func writeScratchCRD(t *testing.T, cases map[string]string) string {
	t.Helper()
	dir := writeScratch(t, cases)
	p := filepath.Join(dir, "deploy/crds/kubeadp.io_examples.yaml")
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(crdYAML), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestCheckCRDFields_Good(t *testing.T) {
	root := writeScratchCRD(t, map[string]string{"01-c.sh": "# x\ncase_crd_01() {\n  kctl apply -f - <<'EOF'\napiVersion: kubeadp.io/v1alpha1\nkind: Example\nmetadata:\n  name: example-1\nspec:\n  displayName: demo\nEOF\n}\n"})
	rep, err := CheckCRDFields(root)
	if err != nil {
		t.Fatalf("CheckCRDFields: %v", err)
	}
	if n := len(rep.ByKind("crd-field")); n != 0 {
		t.Fatalf("expected no crd-field findings, got %v", rep.Items)
	}
}

func TestCheckCRDFields_Bad(t *testing.T) {
	root := writeScratchCRD(t, map[string]string{"01-c.sh": "# x\ncase_crd_01() {\n  kctl apply -f - <<'EOF'\napiVersion: kubeadp.io/v1alpha1\nkind: Example\nmetadata:\n  name: example-1\nspec:\n  doesNotExist: true\nstatus:\n  nope: 1\nEOF\n}\n"})
	rep, err := CheckCRDFields(root)
	if err != nil {
		t.Fatalf("CheckCRDFields: %v", err)
	}
	if n := len(rep.ByKind("crd-field")); n != 2 {
		t.Fatalf("expected two crd-field findings, got %v", rep.Items)
	}
}

// TestCheckCRDFields_MultiDoc proves that a heredoc holding several documents
// separated by "---" is split and each document is checked on its own.
func TestCheckCRDFields_MultiDoc(t *testing.T) {
	root := writeScratchCRD(t, map[string]string{"01-c.sh": "# x\ncase_crd_01() {\n  kctl apply -f - <<'EOF'\napiVersion: kubeadp.io/v1alpha1\nkind: Example\nmetadata:\n  name: example-1\nspec:\n  displayName: demo\n---\napiVersion: kubeadp.io/v1alpha1\nkind: Example\nmetadata:\n  name: example-2\nspec:\n  doesNotExist: true\nEOF\n}\n"})
	rep, err := CheckCRDFields(root)
	if err != nil {
		t.Fatalf("CheckCRDFields: %v", err)
	}
	if n := len(rep.ByKind("crd-field")); n != 1 {
		t.Fatalf("expected one crd-field finding from the second document, got %v", rep.Items)
	}
}

// TestCheckCRDFields_Patch proves that a merge patch (-p/--patch) is checked
// against the resource type named after the patch subcommand.
func TestCheckCRDFields_Patch(t *testing.T) {
	root := writeScratchCRD(t, map[string]string{"01-c.sh": "# x\ncase_crd_01() {\n  kctl patch examples stress-x --type merge -p '{\"spec\":{\"doesNotExist\":true}}'\n}\n"})
	rep, err := CheckCRDFields(root)
	if err != nil {
		t.Fatalf("CheckCRDFields: %v", err)
	}
	if n := len(rep.ByKind("crd-field")); n != 1 {
		t.Fatalf("expected one crd-field finding from the patch, got %v", rep.Items)
	}
}

// TestCheckCRDFields_JSONPatch proves that a JSON patch (a list with op/path)
// has its path pointers checked.
func TestCheckCRDFields_JSONPatch(t *testing.T) {
	root := writeScratchCRD(t, map[string]string{"01-c.sh": "# x\ncase_crd_01() {\n  kctl patch examples stress-x --type json -p '[{\"op\":\"replace\",\"path\":\"/spec/displayName\",\"value\":\"a\"},{\"op\":\"add\",\"path\":\"/spec/nope\",\"value\":1}]'\n}\n"})
	rep, err := CheckCRDFields(root)
	if err != nil {
		t.Fatalf("CheckCRDFields: %v", err)
	}
	if n := len(rep.ByKind("crd-field")); n != 1 {
		t.Fatalf("expected one crd-field finding from the JSON patch path, got %v", rep.Items)
	}
}

// TestCheckCRDFields_Repo runs the field check over the real suite; genuine
// field violations fail, and the share of documents passed over without field
// checking may not grow above the documented baseline (the allow-list).
func TestCheckCRDFields_Repo(t *testing.T) {
	root := RepoRoot()
	if root == "" {
		t.Fatal("repository root not found")
	}
	rep, err := CheckCRDFields(root)
	if err != nil {
		t.Fatalf("CheckCRDFields: %v", err)
	}
	t.Logf("crd counts: docs=%d patches=%d jsonpaths=%d passedOver=%d baseline=%d",
		CRDCounts.docs, CRDCounts.patches, CRDCounts.jsonpaths, CRDCounts.passedOver, crdPassedOverBaseline)
	for _, f := range rep.Items {
		switch f.Kind {
		case "crd-field":
			rep.Print()
			t.Fatalf("crd-field check found %d problems in the real suite", len(rep.Items))
		case "yaml-parse":
			t.Logf("yaml-parse note: %s", f.Msg)
		}
	}
	if CRDCounts.passedOver > crdPassedOverBaseline {
		t.Fatalf("documents passed over without field checking (%d) exceed the baseline (%d); repair or add to the allow-list", CRDCounts.passedOver, crdPassedOverBaseline)
	}
}
