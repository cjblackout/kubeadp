// Copyright Contributors to the kubeadp project

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"sort"
	"strings"

	"github.com/go-logr/logr"
	"github.com/spf13/cobra"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	utilruntime "k8s.io/apimachinery/pkg/util/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/logging"
)

var preflightScheme = runtime.NewScheme()

func init() {
	utilruntime.Must(clientgoscheme.AddToScheme(preflightScheme))
	utilruntime.Must(apiextensionsv1.AddToScheme(preflightScheme))
	utilruntime.Must(kubeadpv1alpha1.AddToScheme(preflightScheme))

	rootCmd.AddCommand(preflightCmd)
}

var preflightCmd = &cobra.Command{
	Use:   "preflight",
	Short: "Run pre-install/pre-upgrade checks for kubeadp",
	Long: `Verify that the kubeadp CRDs are present and current and that no stored object
uses a field or setting that 2026.12.2 drops, refuses, or moves. The checks cover
every prerequisite of the upgrade guide (step 1) that the cluster can answer:
Agents, templates and KubeadpConfig with spec.worker.defaultEngine and no engine,
objects setting both spec.sessions and spec.orchestrator, the removed fields
role/executorImage/serviceAccountName, the settings moved off Agents and templates
(contexts, skills, worker.sandbox, worker.remoteControl, sessionsFrom), AgentSessions
with removed grants.serviceAccount/grants.team or without a model, CronJobs without
a model, Jobs with spec.templateRef and no spec.agentRef, Projects with a Git context
that syncs or authenticates outside spec.repos, and Projects named projects or sessions.

Objects are read unstructured because the current Go types no longer carry the old
fields. Once the new CRDs are applied the API server drops removed fields on read:
the check is then reported as no longer possible and metadata.managedFields is used
where it still records the removed field. Blocking findings exit 1; warnings exit 0.
On a fresh install with no kubeadp CRDs, preflight succeeds. The command only reads.`,
	RunE: func(cmd *cobra.Command, args []string) error {
		logger := initLogger("preflight")
		cfg, err := ctrl.GetConfig()
		if err != nil {
			initFail(logger, "load the kubeconfig", err)
		}
		c, err := client.New(cfg, client.Options{Scheme: preflightScheme})
		if err != nil {
			initFail(logger, "create the kubernetes client", err)
		}
		findings, err := runPreflight(cmd.Context(), c, logger)
		if err != nil {
			initFail(logger, "run the preflight checks", err)
		}

		var blocking []string
		var warnings int
		for _, f := range findings {
			if f.blocking {
				blocking = append(blocking, f.msg)
				logging.Log(logger, logging.LevelError, f.msg, nil, logging.Object(f.kind, f.ns, f.name))
			} else {
				warnings++
				logging.Log(logger, logging.LevelWarn, f.msg, nil, logging.Object(f.kind, f.ns, f.name))
			}
		}

		if len(blocking) > 0 {
			// Every finding has its own line above; the termination message lists them again.
			logging.Log(logger, logging.LevelError, "preflight failed", nil, logging.Object("Command", "", "preflight"), logging.Int("blocking", len(blocking)), logging.Int("warnings", warnings))
			writeTerminationMessage(strings.Join(blocking, "\n"))
			os.Exit(1)
		}
		logging.Log(logger, logging.LevelInfo, "preflight checks passed", nil, logging.Int("warnings", warnings))
		return nil
	},
}

var requiredNewCRDs = []string{
	"teams.kubeadp.io",
	"a2apolicies.kubeadp.io",
}

// preflightFinding is one line of a preflight result. A blocking finding makes the
// command exit 1; a warning keeps it at exit 0. message names the object, the field,
// the consequence and the remedy; kind/ns/name carry the object for logging.
type preflightFinding struct {
	blocking bool
	kind     string
	ns       string
	name     string
	msg      string
}

// removedCheck describes one removed field that 2026.12.2 no longer knows on a
// resource. field is the path under spec; name is the short label used when the
// check becomes impossible.
type removedCheck struct {
	name     string
	field    []string
	blocking bool
	desc     string
	remedy   string
}

// hostRemovedChecks is shared by Agents and AgentTemplates: settings that 2026.12.2
// removes from them (either dropped outright or moved to Project/Job/Session).
var hostRemovedChecks = []removedCheck{
	{name: "role", field: []string{"role"}, blocking: false,
		desc:   "2026.12.2 hosts the workload kinds instead; the controller migrates spec.role once from KUBEADP_ROLE",
		remedy: "set spec.hosts explicitly (worker -> [jobs], orchestrator -> [sessions])"},
	{name: "executorImage", field: []string{"executorImage"}, blocking: false,
		desc:   "2026.12.2 bundles every engine into spec.kubeadpImage and removes the separate executor image",
		remedy: "remove spec.executorImage and reference the rebuilt image via spec.kubeadpImage"},
	{name: "serviceAccountName", field: []string{"serviceAccountName"}, blocking: false,
		desc:   "2026.12.2 always creates the ServiceAccount kubeadp-agent-<name> and removes spec.serviceAccountName",
		remedy: "remove spec.serviceAccountName and retarget RoleBindings to kubeadp-agent-<name>"},
	{name: "contexts", field: []string{"contexts"}, blocking: true,
		desc:   "2026.12.2 drops spec.contexts from Agents and templates (moved to Project/Job/Session); the API server drops the data when the object is written",
		remedy: "copy spec.contexts (synced Git repos to Project.spec.repos) before applying the new CRDs"},
	{name: "skills", field: []string{"skills"}, blocking: true,
		desc:   "2026.12.2 drops spec.skills from Agents and templates; the API server drops the data when the object is written",
		remedy: "move spec.skills to Project/Job/AgentSession before applying the new CRDs"},
	{name: "worker.sandbox", field: []string{"worker", "sandbox"}, blocking: true,
		desc:   "2026.12.2 drops spec.worker.sandbox from Agents and templates; its allow-lists move to spec.grants",
		remedy: "move sandbox.roPaths/envAllow to Project/Job/AgentSession spec.grants.roPaths/env before applying the new CRDs"},
	{name: "worker.remoteControl", field: []string{"worker", "remoteControl"}, blocking: true,
		desc:   "2026.12.2 drops spec.worker.remoteControl from Agents and templates; it moves to the AgentSession",
		remedy: "move spec.worker.remoteControl to AgentSession spec.remoteControl before applying the new CRDs"},
	{name: "orchestrator.instructions.sessionsFrom", field: []string{"orchestrator", "instructions", "sessionsFrom"}, blocking: true,
		desc:   "2026.12.2 drops spec.orchestrator.instructions.sessionsFrom; it moves to the AgentSession",
		remedy: "move it to AgentSession spec.instructions before applying the new CRDs"},
}

func runPreflight(ctx context.Context, c client.Client, logger logr.Logger) ([]preflightFinding, error) {
	p := &preflightRunner{ctx: ctx, c: c, logger: logger}

	var agentsCRD apiextensionsv1.CustomResourceDefinition
	err := c.Get(ctx, client.ObjectKey{Name: "agents.kubeadp.io"}, &agentsCRD)
	if apierrors.IsNotFound(err) {
		logging.Log(logger, logging.LevelInfo, "the agents.kubeadp.io CRD is not installed (fresh install) — OK", nil)
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("check agents.kubeadp.io CRD: %w", err)
	}

	p.checkRequiredCRDs(&agentsCRD)
	for _, r := range preflightResources {
		if err := p.checkResource(r); err != nil {
			p.errs = append(p.errs, fmt.Errorf("check %s: %w", r.plural, err))
		}
	}
	// What could not be read was not checked: never report that as passed.
	return p.findings, errors.Join(p.errs...)
}

// preflightResource is a custom resource whose objects are checked. dropped
// collects the checks that the applied CRD makes impossible.
type preflightResource struct {
	kind, plural string
	check        func(p *preflightRunner, spec *apiextensionsv1.JSONSchemaProps, item *unstructured.Unstructured, dropped map[string]bool)
}

var preflightResources = []preflightResource{
	{"Agent", "agents", func(p *preflightRunner, spec *apiextensionsv1.JSONSchemaProps, item *unstructured.Unstructured, dropped map[string]bool) {
		p.checkHostObject("Agent", spec, item, true, dropped)
	}},
	{"AgentTemplate", "agenttemplates", func(p *preflightRunner, spec *apiextensionsv1.JSONSchemaProps, item *unstructured.Unstructured, dropped map[string]bool) {
		p.checkHostObject("AgentTemplate", spec, item, false, dropped)
	}},
	{"KubeadpConfig", "kubeadpconfigs", func(p *preflightRunner, spec *apiextensionsv1.JSONSchemaProps, item *unstructured.Unstructured, dropped map[string]bool) {
		p.checkKubeadpConfigObject(item.GetName(), spec, item, dropped)
	}},
	{"AgentSession", "agentsessions", func(p *preflightRunner, spec *apiextensionsv1.JSONSchemaProps, item *unstructured.Unstructured, dropped map[string]bool) {
		p.checkAgentSessionObject(item.GetNamespace(), item.GetName(), spec, item, dropped)
	}},
	{"CronJob", "cronjobs", func(p *preflightRunner, _ *apiextensionsv1.JSONSchemaProps, item *unstructured.Unstructured, _ map[string]bool) {
		p.checkCronJobObject(item.GetNamespace(), item.GetName(), item)
	}},
	{"Job", "jobs", func(p *preflightRunner, spec *apiextensionsv1.JSONSchemaProps, item *unstructured.Unstructured, dropped map[string]bool) {
		p.checkJobObject(item.GetNamespace(), item.GetName(), spec, item, dropped)
	}},
	{"Project", "projects", func(p *preflightRunner, _ *apiextensionsv1.JSONSchemaProps, item *unstructured.Unstructured, _ map[string]bool) {
		p.checkProjectObject(item.GetNamespace(), item.GetName(), item)
	}},
}

func (p *preflightRunner) checkResource(r preflightResource) error {
	spec, exists, err := p.specSchema(r.plural + ".kubeadp.io")
	if err != nil {
		return err
	}
	if !exists {
		logging.Log(p.logger, logging.LevelInfo, "the CRD "+r.plural+".kubeadp.io is not installed; its objects are not checked", nil)
		return nil
	}
	list, err := p.listResource(r.kind)
	if err != nil {
		return err
	}
	dropped := map[string]bool{}
	for i := range list.Items {
		r.check(p, spec, &list.Items[i], dropped)
	}
	p.reportImpossible(r.kind, dropped)
	return nil
}

type preflightRunner struct {
	ctx      context.Context
	c        client.Client
	logger   logr.Logger
	findings []preflightFinding
	errs     []error
}

func (p *preflightRunner) add(blocking bool, kind, ns, name, msg string) {
	p.findings = append(p.findings, preflightFinding{blocking: blocking, kind: kind, ns: ns, name: name, msg: msg})
}

// objName renders kind + fully-qualified name for a messages (kind ns/name, or
// kind name for a cluster-scoped object).
func objName(kind, ns, name string) string {
	if ns != "" {
		return fmt.Sprintf("%s %s/%s", kind, ns, name)
	}
	return fmt.Sprintf("%s %s", kind, name)
}

func (p *preflightRunner) checkRequiredCRDs(agentsCRD *apiextensionsv1.CustomResourceDefinition) {
	for _, name := range requiredNewCRDs {
		var crd apiextensionsv1.CustomResourceDefinition
		if err := p.c.Get(p.ctx, client.ObjectKey{Name: name}, &crd); err != nil {
			if apierrors.IsNotFound(err) {
				p.add(true, "CustomResourceDefinition", "", name,
					fmt.Sprintf("missing CRD %q — apply the 2026.12.2+ CRDs first", name))
			} else {
				p.errs = append(p.errs, fmt.Errorf("check CRD %s: %w", name, err))
			}
		}
	}
	if !crdHasTeamRef(agentsCRD) {
		p.add(true, "CustomResourceDefinition", "", "agents.kubeadp.io",
			`CRD "agents.kubeadp.io" is outdated (missing spec.teamRef) — apply the 2026.12.2+ CRDs first`)
	}
}

// specSchema returns the "spec" JSON schema of a CRD, and whether the CRD exists.
// A nil schema means the served version carries no schema.
func (p *preflightRunner) specSchema(crdName string) (*apiextensionsv1.JSONSchemaProps, bool, error) {
	var crd apiextensionsv1.CustomResourceDefinition
	if err := p.c.Get(p.ctx, client.ObjectKey{Name: crdName}, &crd); err != nil {
		if apierrors.IsNotFound(err) {
			return nil, false, nil
		}
		return nil, false, err
	}
	for _, v := range crd.Spec.Versions {
		if v.Served && v.Schema != nil && v.Schema.OpenAPIV3Schema != nil {
			if spec, ok := v.Schema.OpenAPIV3Schema.Properties["spec"]; ok {
				return &spec, true, nil
			}
		}
	}
	return nil, true, nil
}

func (p *preflightRunner) listResource(kind string) (*unstructured.UnstructuredList, error) {
	li := &unstructured.UnstructuredList{}
	li.SetGroupVersionKind(schema.GroupVersionKind{
		Group: "kubeadp.io", Version: "v1alpha1", Kind: kind + "List",
	})
	return li, p.c.List(p.ctx, li)
}

func (p *preflightRunner) checkHostObject(kind string, schema *apiextensionsv1.JSONSchemaProps, u *unstructured.Unstructured, withTeamRef bool, dropped map[string]bool) {
	ns, name := u.GetNamespace(), u.GetName()
	obj := objName(kind, ns, name)
	spec, _, _ := unstructured.NestedMap(u.Object, "spec")
	managed := u.GetManagedFields()

	if withTeamRef {
		p.checkTeamRef(ns, name, spec)
	}

	if isSet(spec["sessions"]) && isSet(spec["orchestrator"]) {
		p.add(true, kind, ns, name, fmt.Sprintf("%s: both spec.sessions and spec.orchestrator are set — 2026.12.2 rejects an object that sets both. Remedy: keep only spec.sessions and move the orchestrator settings there.", obj))
	}

	engine, _ := spec["engine"].(string)
	if defEng, present := mapAt(spec, "worker", "defaultEngine"); present && isSetString(defEng) && strings.TrimSpace(engine) == "" {
		p.add(true, kind, ns, name, fmt.Sprintf("%s: spec.worker.defaultEngine is set but spec.engine is not — 2026.12.2 drops the default, so the %s would silently run the default engine. Remedy: set spec.engine to the value of spec.worker.defaultEngine.", obj, kind))
	} else if !present && schema != nil && !schemaHasPath(schema, []string{"worker", "defaultEngine"}) {
		dropped["worker.defaultEngine"] = true
		p.removedManagedData(kind, ns, name, managed, []string{"spec", "worker", "defaultEngine"}, "verify spec.engine was configured on the "+kind)
	}

	for _, rc := range hostRemovedChecks {
		p.removeField(kind, ns, name, schema, spec, managed, dropped, rc)
	}
}

// removeField reports a removed field of an object: when the field is still readable
// it is a normal finding; once the new CRDs drop it, the finding becomes a warning
// derived from metadata.managedFields, and the check is marked impossible.
func (p *preflightRunner) removeField(kind, ns, name string, schema *apiextensionsv1.JSONSchemaProps, spec map[string]interface{}, managed []metav1.ManagedFieldsEntry, dropped map[string]bool, rc removedCheck) {
	obj := objName(kind, ns, name)
	value, present := mapAt(spec, rc.field...)
	if present && isSet(value) {
		p.add(rc.blocking, kind, ns, name, fmt.Sprintf("%s: spec.%s is set — %s. Remedy: %s", obj, strings.Join(rc.field, "."), rc.desc, rc.remedy))
		return
	}
	if schema != nil && !schemaHasPath(schema, rc.field) {
		dropped[rc.name] = true
		p.removedManagedData(kind, ns, name, managed, append([]string{"spec"}, rc.field...), rc.remedy)
	}
}

// removedManagedData emits a warning when metadata.managedFields still records the
// removed field (the API server has dropped it from the read spec).
func (p *preflightRunner) removedManagedData(kind, ns, name string, managed []metav1.ManagedFieldsEntry, path []string, remedy string) {
	if managedFieldsHas(managed, path) {
		obj := objName(kind, ns, name)
		p.add(false, kind, ns, name, fmt.Sprintf("%s: spec.%s was set but the applied CRDs have dropped it — the old value is no longer readable. Remedy: %s", obj, strings.Join(path[1:], "."), remedy))
	}
}

func (p *preflightRunner) reportImpossible(kind string, dropped map[string]bool) {
	if len(dropped) == 0 {
		return
	}
	names := make([]string, 0, len(dropped))
	for k := range dropped {
		names = append(names, k)
	}
	sort.Strings(names)
	logging.Log(p.logger, logging.LevelInfo, fmt.Sprintf("%s: the applied CRDs drop the removed fields on read, so their checks are no longer possible: %s (metadata.managedFields is used where it still records them)", kind, strings.Join(names, ", ")), nil)
}

func (p *preflightRunner) checkTeamRef(ns, name string, spec map[string]interface{}) {
	tr, present := mapAt(spec, "teamRef")
	if !present {
		p.add(true, "Agent", ns, name, fmt.Sprintf("Agent %s/%s: spec.teamRef is missing — every Agent must name its Team. Remedy: create the Team and set spec.teamRef.", ns, name))
		return
	}
	teamMap, _ := tr.(map[string]interface{})
	rawName, _ := teamMap["name"]
	teamName, _ := rawName.(string)
	if strings.TrimSpace(teamName) == "" {
		p.add(true, "Agent", ns, name, fmt.Sprintf("Agent %s/%s: spec.teamRef.name is empty — every Agent must name its Team. Remedy: set spec.teamRef.name.", ns, name))
		return
	}
	var team unstructured.Unstructured
	team.SetGroupVersionKind(schema.GroupVersionKind{Group: "kubeadp.io", Version: "v1alpha1", Kind: "Team"})
	if err := p.c.Get(p.ctx, client.ObjectKey{Namespace: ns, Name: teamName}, &team); err != nil {
		if apierrors.IsNotFound(err) {
			p.add(true, "Agent", ns, name, fmt.Sprintf("Agent %s/%s: references missing Team %q. Remedy: create the Team before upgrading.", ns, name, teamName))
		} else {
			p.errs = append(p.errs, fmt.Errorf("check Team %s/%s: %w", ns, teamName, err))
		}
	}
}

func (p *preflightRunner) checkKubeadpConfigObject(name string, schema *apiextensionsv1.JSONSchemaProps, item *unstructured.Unstructured, dropped map[string]bool) {
	obj := objName("KubeadpConfig", "", name)
	spec, _, _ := unstructured.NestedMap(item.Object, "spec")
	managed := item.GetManagedFields()

	var agentEng string
	if ad, ok := spec["agentDefaults"].(map[string]interface{}); ok {
		agentEng, _ = ad["engine"].(string)
	}
	if defEng, present := mapAt(spec, "workerDefaults", "defaultEngine"); present && isSetString(defEng) && strings.TrimSpace(agentEng) == "" {
		p.add(true, "KubeadpConfig", "", name, fmt.Sprintf("%s: spec.workerDefaults.defaultEngine is set but spec.agentDefaults.engine is not — 2026.12.2 takes the engine from agentDefaults.engine. Remedy: set spec.agentDefaults.engine.", obj))
	} else if !present && schema != nil && !schemaHasPath(schema, []string{"workerDefaults", "defaultEngine"}) {
		dropped["workerDefaults.defaultEngine"] = true
		p.removedManagedData("KubeadpConfig", "", name, managed, []string{"spec", "workerDefaults", "defaultEngine"}, "verify spec.agentDefaults.engine was configured")
	}
}

func (p *preflightRunner) checkAgentSessionObject(ns, name string, schema *apiextensionsv1.JSONSchemaProps, item *unstructured.Unstructured, dropped map[string]bool) {
	obj := objName("AgentSession", ns, name)
	spec, _, _ := unstructured.NestedMap(item.Object, "spec")
	managed := item.GetManagedFields()

	for _, rc := range []removedCheck{
		{name: "grants.serviceAccount", field: []string{"grants", "serviceAccount"}, blocking: true,
			desc:   "2026.12.2 removes spec.grants.serviceAccount — sessions no longer get the Agent account",
			remedy: "replace spec.grants.serviceAccount with spec.access"},
		{name: "grants.team", field: []string{"grants", "team"}, blocking: true,
			desc:   "2026.12.2 removes spec.grants.team — sessions start Jobs through the server using spec.access",
			remedy: "replace spec.grants.team with spec.access"},
	} {
		p.removeField("AgentSession", ns, name, schema, spec, managed, dropped, rc)
	}

	model, _ := spec["model"].(string)
	if strings.TrimSpace(model) == "" {
		p.add(false, "AgentSession", ns, name, fmt.Sprintf("%s: spec.model is not set — model is mandatory for sessions in 2026.12.2 (the stored session keeps running until its spec is modified). Remedy: set spec.model.", obj))
	}

	if isSet(spec["grants"]) {
		if sb, ok := spec["sandbox"].(bool); ok && !sb {
			p.add(true, "AgentSession", ns, name, fmt.Sprintf("%s: spec.grants is set but spec.sandbox is false — 2026.12.2 rejects grants while the sandbox is disabled. Remedy: enable spec.sandbox or remove spec.grants.", obj))
		}
	}
}

func (p *preflightRunner) checkCronJobObject(ns, name string, item *unstructured.Unstructured) {
	obj := objName("CronJob", ns, name)
	model, _, _ := unstructured.NestedString(item.Object, "spec", "jobTemplate", "spec", "model")
	if strings.TrimSpace(model) == "" {
		p.add(true, "CronJob", ns, name, fmt.Sprintf("%s: spec.jobTemplate.spec.model is not set — model is mandatory for Jobs, so the CronJob cannot create Jobs in 2026.12.2. Remedy: set spec.jobTemplate.spec.model.", obj))
	}
}

func (p *preflightRunner) checkJobObject(ns, name string, schema *apiextensionsv1.JSONSchemaProps, item *unstructured.Unstructured, dropped map[string]bool) {
	obj := objName("Job", ns, name)
	spec, _, _ := unstructured.NestedMap(item.Object, "spec")
	managed := item.GetManagedFields()

	hasTemplateRef := isSet(spec["templateRef"])
	agentSet := false
	if am, ok := spec["agentRef"].(map[string]interface{}); ok {
		agentSet = isSetString(am["name"])
	}
	if hasTemplateRef && !agentSet {
		p.add(true, "Job", ns, name, fmt.Sprintf("%s: spec.templateRef is set without spec.agentRef — templateRef is removed in 2026.12.2 and the finished template Job must be deleted before the new CRDs. Remedy: create an Agent from the template, point a new Job at spec.agentRef, and delete this Job.", obj))
		return
	}
	if schema != nil && !schemaHasPath(schema, []string{"templateRef"}) {
		dropped["templateRef"] = true
		if !agentSet && managedFieldsHas(managed, []string{"spec", "templateRef"}) {
			p.add(false, "Job", ns, name, fmt.Sprintf("%s: spec.templateRef was set without spec.agentRef and the applied CRDs have dropped it — verify this finished template Job was deleted. Remedy: delete the Job (it can no longer reference a template).", obj))
		}
	}
}

func (p *preflightRunner) checkProjectObject(ns, name string, item *unstructured.Unstructured) {
	if name == "projects" || name == "sessions" {
		p.add(true, "Project", ns, name, fmt.Sprintf("%s: the Project is named %q, a reserved name in 2026.12.2. Remedy: rename the Project (create a new one and repoint its Agents).", objName("Project", ns, name), name))
	}
	spec, _, _ := unstructured.NestedMap(item.Object, "spec")
	p.checkProjectGitContexts(ns, name, spec)
}

// checkProjectGitContexts applies the rules of the Project status: a Secret is
// used only when a repository under spec.repos reads the same host with it, and
// a sync only works there.
func (p *preflightRunner) checkProjectGitContexts(ns, name string, spec map[string]interface{}) {
	obj := objName("Project", ns, name)
	repos, _ := spec["repos"].([]interface{})
	contexts, _ := spec["contexts"].([]interface{})
	for _, raw := range contexts {
		item, _ := raw.(map[string]interface{})
		if item["type"] != "Git" {
			continue
		}
		ctxName, _ := item["name"].(string)
		repository, _ := stringAt(item, "git", "repository")
		secret, _ := stringAt(item, "git", "secretRef", "name")
		sync, _ := mapAt(item, "git", "sync", "enabled")
		var sameSecret, sameRepo bool
		for _, r := range repos {
			repo, _ := r.(map[string]interface{})
			repoURL, _ := stringAt(repo, "git", "repository")
			repoSecret, _ := stringAt(repo, "git", "secretRef", "name")
			sameSecret = sameSecret || repoSecret == secret && gitHostOf(repoURL) == gitHostOf(repository)
			sameRepo = sameRepo || repoURL == repository
		}
		if secret != "" && !sameSecret {
			p.add(true, "Project", ns, name, fmt.Sprintf("%s: context %q (%s) has the secretRef %q, but no repository under spec.repos reads this host with it — every run of the Project fails. Remedy: move the repository to spec.repos with its secretRef.", obj, ctxName, repository, secret))
		} else if sync == true && !sameRepo {
			p.add(false, "Project", ns, name, fmt.Sprintf("%s: context %q (%s) has a sync — only repositories under spec.repos are synced, a run fetches the context once when it starts. Remedy: move the repository to spec.repos or remove the sync.", obj, ctxName, repository))
		}
	}
}

// gitHostOf returns the lower-case host of an https URL, or the URL itself.
func gitHostOf(raw string) string {
	if u, err := url.Parse(raw); err == nil && u.Host != "" {
		return strings.ToLower(u.Host)
	}
	return raw
}

func stringAt(m map[string]interface{}, path ...string) (string, bool) {
	v, _ := mapAt(m, path...)
	s, ok := v.(string)
	return s, ok
}

// crdHasTeamRef reports whether the served agents CRD schema still knows spec.teamRef.
func crdHasTeamRef(crd *apiextensionsv1.CustomResourceDefinition) bool {
	for _, v := range crd.Spec.Versions {
		if !v.Served || v.Schema == nil || v.Schema.OpenAPIV3Schema == nil {
			continue
		}
		specProp, ok := v.Schema.OpenAPIV3Schema.Properties["spec"]
		if !ok {
			continue
		}
		if _, ok := specProp.Properties["teamRef"]; ok {
			return true
		}
	}
	return false
}

// schemaHasPath walks the OpenAPIV3 properties under a spec schema to see whether a
// (nested) property exists at path.
func schemaHasPath(s *apiextensionsv1.JSONSchemaProps, path []string) bool {
	cur := s
	for _, seg := range path {
		if cur == nil {
			return false
		}
		next, ok := cur.Properties[seg]
		if !ok {
			return false
		}
		cur = &next
	}
	return true
}

// managedFieldsHas reports whether any manager still records a field path in its
// fieldsV1 (the JSON form {"f:spec":{"f:worker":{...}}}) — used to detect removed
// fields whose values the API server has already dropped on read.
func managedFieldsHas(managed []metav1.ManagedFieldsEntry, path []string) bool {
	for _, e := range managed {
		if e.FieldsV1 == nil || len(e.FieldsV1.Raw) == 0 {
			continue
		}
		var root map[string]json.RawMessage
		if err := json.Unmarshal(e.FieldsV1.Raw, &root); err != nil {
			continue
		}
		cur := root
		ok := true
		for _, seg := range path {
			raw, exists := cur["f:"+seg]
			if !exists {
				ok = false
				break
			}
			var next map[string]json.RawMessage
			if err := json.Unmarshal(raw, &next); err != nil {
				ok = false
				break
			}
			cur = next
		}
		if ok {
			return true
		}
	}
	return false
}

// mapAt reads a value by path from an unstructured map. The final segment may hold
// any value; intermediate segments must be maps.
func mapAt(m map[string]interface{}, path ...string) (interface{}, bool) {
	if len(path) == 0 {
		return nil, false
	}
	var cur interface{} = m
	for _, seg := range path {
		mm, ok := cur.(map[string]interface{})
		if !ok {
			return nil, false
		}
		cur, ok = mm[seg]
		if !ok {
			return nil, false
		}
	}
	return cur, true
}

// isSet reports whether an unstructured value is meaningfully set (non-empty string,
// true bool, non-empty slice or map, or any other non-nil scalar).
func isSet(v interface{}) bool {
	switch t := v.(type) {
	case nil:
		return false
	case string:
		return strings.TrimSpace(t) != ""
	case bool:
		return t
	case []interface{}:
		return len(t) > 0
	case map[string]interface{}:
		return len(t) > 0
	default:
		return true
	}
}

func isSetString(v interface{}) bool {
	s, _ := v.(string)
	return strings.TrimSpace(s) != ""
}
