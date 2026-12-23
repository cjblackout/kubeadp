// Copyright Contributors to the kubeadp project

package controller

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
)

// AgentConditionTemplateValid reports whether the Agent may use its template. While it is
// False the controller leaves the running pod of the Agent as it is.
const AgentConditionTemplateValid = "TemplateValid"

// DefaultWorkspaceDir is the working directory of an Agent when nothing else names one.
const DefaultWorkspaceDir = "/workspace"

// templateProblem is the reason why an Agent may not use its template.
type templateProblem struct{ Reason, Message string }

// checkTemplate compares an Agent with the template it names: a template is a type of Agent,
// so the engine and the role must agree, and a template of a team or project is for its
// members only. It returns nil when the Agent may use the template.
func checkTemplate(agent *kubeadpv1alpha1.Agent, tmpl *kubeadpv1alpha1.AgentTemplate, clusterCfg *kubeadpv1alpha1.KubeadpConfig) *templateProblem {
	engine := agent.Spec.Engine
	if engine == nil && agent.Spec.Worker != nil {
		engine = agent.Spec.Worker.DefaultEngine
	}
	if tmplEngine := ResolveEffectiveEngine(nil, tmpl, clusterCfg); engine != nil && *engine != "" && *engine != tmplEngine {
		return &templateProblem{"EngineMismatch", fmt.Sprintf(
			"template %q is for the engine %s, the Agent asks for %s: use a template for %s", tmpl.Name, tmplEngine, *engine, *engine)}
	}
	if role, tmplRole := agent.Spec.Role, templateRole(tmpl); role != "" && role != tmplRole {
		return &templateProblem{"RoleMismatch", fmt.Sprintf(
			"template %q is for the role %s, the Agent has the role %s", tmpl.Name, tmplRole, role)}
	}
	if agent.Spec.Role == "" {
		if agent.Spec.Orchestrator != nil && templateRole(tmpl) != kubeadpv1alpha1.AgentRoleOrchestrator {
			return &templateProblem{"RoleMismatch", fmt.Sprintf(
				"spec.orchestrator is set, but template %q is for the role %s", tmpl.Name, templateRole(tmpl))}
		}
		if agent.Spec.Worker != nil && templateRole(tmpl) != kubeadpv1alpha1.AgentRoleWorker {
			return &templateProblem{"RoleMismatch", fmt.Sprintf(
				"spec.worker is set, but template %q is for the role %s", tmpl.Name, templateRole(tmpl))}
		}
	}
	if t := tmpl.Spec.TeamRef; t != nil && (agent.Spec.TeamRef == nil || agent.Spec.TeamRef.Name != t.Name) {
		return &templateProblem{"OtherTeam", fmt.Sprintf(
			"template %q is only for Agents of the team %q", tmpl.Name, t.Name)}
	}
	if p := tmpl.Spec.ProjectRef; p != nil && !slices.ContainsFunc(agent.Spec.Projects, func(r kubeadpv1alpha1.ProjectReference) bool { return r.Name == p.Name }) {
		return &templateProblem{"OtherProject", fmt.Sprintf(
			"template %q is only for Agents of the project %q", tmpl.Name, p.Name)}
	}
	return nil
}

func templateRole(tmpl *kubeadpv1alpha1.AgentTemplate) kubeadpv1alpha1.AgentRole {
	if tmpl != nil && tmpl.Spec.Role == kubeadpv1alpha1.AgentRoleOrchestrator {
		return kubeadpv1alpha1.AgentRoleOrchestrator
	}
	return kubeadpv1alpha1.AgentRoleWorker
}

// agentDefaults reads the platform defaults of Agents. A failed read is an error: going on
// without them would roll the pods of every Agent that relies on them.
func agentDefaults(ctx context.Context, reader client.Reader) (*kubeadpv1alpha1.AgentDefaultsConfig, error) {
	var config kubeadpv1alpha1.KubeadpConfig
	if err := reader.Get(ctx, client.ObjectKey{Name: KubeadpConfigName}, &config); err != nil {
		if apierrors.IsNotFound(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("read KubeadpConfig: %w", err)
	}
	return config.Spec.AgentDefaults, nil
}

// applyAgentDefaults fills in what neither the Agent nor its template sets.
func (c *agentConfig) applyAgentDefaults(d *kubeadpv1alpha1.AgentDefaultsConfig) {
	if d != nil {
		c.workspaceDir = defaultString(c.workspaceDir, d.WorkspaceDir)
		c.podSpec = mergePodSpec(c.podSpec, d.PodSpec)
		c.caBundle = firstNonNilPtr(c.caBundle, d.CABundle)
		c.imagePullSecrets = inheritNamed(c.imagePullSecrets, d.ImagePullSecrets, nil, pullSecretKeys)
	}
	c.workspaceDir = defaultString(c.workspaceDir, DefaultWorkspaceDir)
	if c.podSpec != nil {
		c.extraEnv = c.podSpec.ExtraEnv
		c.systemContainers = c.podSpec.SystemContainers
	}
}

// inheritedValues lists what an Agent takes from its template and from the platform defaults:
// a field, or the entry of a named list. It reads the objects the way users write them, so a
// new field of the template needs no code here.
func inheritedValues(agent *kubeadpv1alpha1.Agent, tmpl *kubeadpv1alpha1.AgentTemplate, defaults *kubeadpv1alpha1.AgentDefaultsConfig) []kubeadpv1alpha1.InheritedValue {
	own := specMap(agent.Spec)
	var out []kubeadpv1alpha1.InheritedValue
	add := func(from map[string]any, source string) {
		for _, field := range inheritedFields(own, from, "", source == "template") {
			out = append(out, kubeadpv1alpha1.InheritedValue{Field: field, From: source})
		}
	}
	if tmpl != nil {
		from := specMap(tmpl.Spec)
		for _, k := range []string{"teamRef", "projectRef", "agentImage", "attachImage", "command"} {
			delete(from, k)
		}
		omitTemplateEntries(from, agent.Spec.TemplateRef)
		if own["config"] != nil || own["configRef"] != nil {
			delete(from, "config")
			delete(from, "configRef")
		}
		add(from, "template")
		own = overlay(own, from)
	}
	if defaults != nil {
		add(specMap(defaults), "platform")
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Field < out[j].Field })
	return out
}

func specMap(spec any) map[string]any {
	m := map[string]any{}
	if raw, err := json.Marshal(spec); err == nil {
		_ = json.Unmarshal(raw, &m)
	}
	return m
}

func omitTemplateEntries(from map[string]any, ref *kubeadpv1alpha1.AgentTemplateReference) {
	if ref == nil || len(ref.Omit) == 0 {
		return
	}
	for _, list := range []string{"contexts", "skills", "plugins", "credentials", "extraPorts", "imagePullSecrets"} {
		if entries, ok := from[list].([]any); ok {
			from[list] = slices.DeleteFunc(entries, func(e any) bool { return omitted(ref.Omit, entryName(e)) })
		}
	}
}

func entryName(e any) string {
	m, _ := e.(map[string]any)
	name, _ := m["name"].(string)
	return name
}

// inheritedFields returns the paths of base that own does not set. The blocks of a spec
// (podSpec, worker, quota, ...) are compared field by field, the engine configuration as one.
func inheritedFields(own, base map[string]any, prefix string, deep bool) []string {
	var out []string
	for k, v := range base {
		path := prefix + k
		mine, set := own[k]
		switch val := v.(type) {
		case []any:
			ownNames := map[string]bool{}
			if entries, ok := mine.([]any); ok {
				for _, e := range entries {
					ownNames[entryName(e)] = true
				}
			}
			for _, e := range val {
				name := entryName(e)
				switch {
				case name == "" && !set:
					out = append(out, path)
				case name != "" && !ownNames[name]:
					out = append(out, path+"/"+name)
				}
			}
		case map[string]any:
			sub, _ := mine.(map[string]any)
			if prefix == "" && k != "config" && k != "configRef" {
				out = append(out, inheritedFields(sub, val, path+".", deep)...)
			} else if !set {
				out = append(out, path)
			}
		default:
			if !set {
				out = append(out, path)
			}
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// overlay returns base with the values of own on top, block by block.
func overlay(own, base map[string]any) map[string]any {
	out := map[string]any{}
	for k, v := range base {
		out[k] = v
	}
	for k, v := range own {
		a, okA := v.(map[string]any)
		b, okB := out[k].(map[string]any)
		if okA && okB {
			out[k] = overlay(a, b)
			continue
		}
		out[k] = v
	}
	return out
}

// omitted reports whether spec.templateRef.omit names an entry of a template list. A plugin is
// named with or without its version.
func omitted(omit []string, name string) bool {
	return name != "" && (slices.Contains(omit, name) || slices.Contains(omit, pluginPackage(name)))
}

// pluginPackage returns the npm package of a plugin without its version.
func pluginPackage(name string) string {
	if i := strings.LastIndex(name, "@"); i > 0 {
		return name[:i]
	}
	return name
}
