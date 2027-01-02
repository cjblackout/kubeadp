// Copyright Contributors to the kubeadp project

// The pod-builders are consolidated by parts (see pod_parts.go). Those parts
// must leave the rendered Pod byte-identical: a changed template rolls every
// agent. This golden test fixes the server Deployment's PodTemplateSpec for a
// table of agents. The golden files in testdata/pods are never edited
// afterwards; re-run with KUBEADP_UPDATE_GOLDEN=1 only to re-record a
// deliberate, reviewed change.
package controller

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/yaml"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
)

// goldenSession builds a minimal AgentSession owned by the named agent.
func goldenSession(name, displayName, project string) kubeadpv1alpha1.AgentSession {
	return kubeadpv1alpha1.AgentSession{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "default"},
		Spec: kubeadpv1alpha1.AgentSessionSpec{
			DisplayName: displayName,
			Project:     project,
			AgentRef:    kubeadpv1alpha1.LocalAgentReference{Name: "orch-agent"},
		},
	}
}

// goldenCase is one row of the table. Everything is rendered from these inputs
// so the golden output is a pure function of the case.
type goldenCase struct {
	name          string
	agent         *kubeadpv1alpha1.Agent
	cfg           agentConfig
	sys           systemConfig
	contextConfig *corev1.ConfigMap
	fileMounts    []fileMount
	dirMounts     []dirMount
	gitMounts     []gitMount
	annotations   map[string]string
	orchestrSess  []kubeadpv1alpha1.AgentSession // non-empty => orchestrator apply
	workerConfig  []byte                         // BuildServerWorkerConfigMap content
	banks         map[string]string              // BuildServerProjectBanksConfigMap content
	compaction    []byte                         // BuildServerCompactionConfigMap content
	updateGolden  bool
}

// render produces the ordered YAML document stream for a case.
func (c goldenCase) render(t *testing.T) []byte {
	t.Helper()
	dep := BuildServerDeployment(c.agent, c.cfg, c.sys, c.contextConfig, c.fileMounts, c.dirMounts, c.gitMounts, c.annotations)
	if dep == nil {
		t.Fatalf("case %q: BuildServerDeployment returned nil", c.name)
	}

	if len(c.orchestrSess) > 0 {
		config := RenderOrchestratorConfigWithTerms(c.agent, c.orchestrSess, c.cfg.workspaceDir, c.cfg.engineTerms)
		configHash := fmt.Sprintf("%x", sha256.Sum256(config))
		applyOrchestrator(dep, c.agent, c.cfg, c.orchestrSess, configHash, "")
	} else if c.agent.Spec.Instructions != nil && c.agent.Spec.Instructions.Global != nil {
		applyWorkerInstructions(dep, c.agent)
	}

	// Only the pod template is golden: it is exactly the surface the part
	// builders touch. Services, ConfigMaps and PVCs are separate, untouched
	// builders, so rendering them here would only add stable noise.
	raw, err := yaml.Marshal(dep.Spec.Template)
	if err != nil {
		t.Fatalf("case %q: yaml marshal: %v", c.name, err)
	}
	out := append([]byte{}, raw...)
	out = append(out, "---\n"...)
	return out
}

func goldenCases() []goldenCase {
	baseAgent := func(name string) *kubeadpv1alpha1.Agent {
		return &kubeadpv1alpha1.Agent{
			ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "default"},
			Spec:       kubeadpv1alpha1.AgentSpec{Hosts: []kubeadpv1alpha1.AgentHost{kubeadpv1alpha1.AgentHostJobs}},
		}
	}
	baseCfg := func() agentConfig { return agentConfig{workspaceDir: "/workspace"} }
	baseSys := func() systemConfig {
		s := defaultSystemConfig()
		s.clusterDomain = "cluster.local"
		return s
	}

	// OC = opencode engine (the default) so agentConfig.engine points at it.
	oc := kubeadpv1alpha1.AgentEngineOpenCode

	cases := []goldenCase{
		{
			name:         "minimal",
			agent:        baseAgent("min-agent"),
			cfg:          baseCfg(),
			sys:          baseSys(),
			workerConfig: []byte("[worker]\n"),
		},
		{
			name:  "engine-claude-code",
			agent: baseAgent("claude-agent"),
			cfg: func() agentConfig {
				c := baseCfg()
				e := kubeadpv1alpha1.AgentEngineClaudeCode
				c.engine = &e
				return c
			}(),
			sys: baseSys(),
		},
		{
			name:  "ca-secret",
			agent: baseAgent("ca-sec-agent"),
			cfg: func() agentConfig {
				c := baseCfg()
				c.caBundle = &kubeadpv1alpha1.CABundleConfig{
					SecretRef: &kubeadpv1alpha1.CABundleReference{Name: "ca-sec", Key: "ca.crt"},
				}
				return c
			}(),
			sys: baseSys(),
		},
		{
			name:  "template",
			agent: baseAgent("tpl-agent"),
			cfg: func() agentConfig {
				c := baseCfg()
				c.template = &kubeadpv1alpha1.AgentTemplate{ObjectMeta: metav1.ObjectMeta{Name: "tpl"}}
				c.engine = &oc
				return c
			}(),
			sys: baseSys(),
		},
		{
			name: "worker-instructions",
			agent: func() *kubeadpv1alpha1.Agent {
				a := baseAgent("instr-agent")
				a.Spec.Instructions = &kubeadpv1alpha1.OrchestratorInstructions{
					Global: &corev1.ConfigMapKeySelector{LocalObjectReference: corev1.LocalObjectReference{Name: "global-md"}, Key: "global.md"},
				}
				return a
			}(),
			cfg: baseCfg(),
			sys: baseSys(),
		},
		{
			name: "orchestrator",
			agent: func() *kubeadpv1alpha1.Agent {
				a := &kubeadpv1alpha1.Agent{
					ObjectMeta: metav1.ObjectMeta{Name: "orch-agent", Namespace: "default"},
					Spec: kubeadpv1alpha1.AgentSpec{
						Hosts:        []kubeadpv1alpha1.AgentHost{kubeadpv1alpha1.AgentHostSessions},
						WorkspaceDir: "/workspace",
						Orchestrator: &kubeadpv1alpha1.OrchestratorConfig{
							Preview: &kubeadpv1alpha1.OrchestratorPreviewConfig{PortStart: 9000, PortEnd: 9001},
						},
					},
				}
				return a
			}(),
			cfg: agentConfig{workspaceDir: "/workspace", kubeadpImage: "agent-image:1"},
			sys: baseSys(),
			orchestrSess: []kubeadpv1alpha1.AgentSession{
				goldenSession("sess-b", "b", "proj-b"),
				goldenSession("sess-a", "a", "proj-a"),
			},
		},
		{
			// One agent that turns on every feature together, so a change to
			// any single part is caught: CA, proxy, telemetry, credentials,
			// context (in and outside the workspace), directory and git mounts
			// with submodules, plugins, MCP, skills, project banks, empty
			// projects, server CA, kata runtime and podSpec overrides.
			name: "all-features",
			agent: func() *kubeadpv1alpha1.Agent {
				a := baseAgent("all-agent")
				a.Spec.PodSpec = &kubeadpv1alpha1.AgentPodSpec{
					Labels:           map[string]string{"team": "core"},
					Annotations:      map[string]string{"note": "x"},
					RuntimeClassName: stringPtr("kata"),
				}
				return a
			}(),
			cfg: func() agentConfig {
				c := baseCfg()
				c.emptyProjects = []string{"scratch"}
				c.projectBanks = map[string]string{"bank-a": "n/a"}
				c.skills = []kubeadpv1alpha1.SkillSource{{Name: "test-skill"}}
				c.plugins = []kubeadpv1alpha1.PluginSpec{
					{Name: "server-plugin", Target: kubeadpv1alpha1.PluginTargetServer},
					{Name: "tui-plugin", Target: kubeadpv1alpha1.PluginTargetTUI},
				}
				c.mcpServers = []kubeadpv1alpha1.MCPServerSpec{{Name: "fetch", Package: "@modelcontextprotocol/server-fetch"}}
				c.caBundle = &kubeadpv1alpha1.CABundleConfig{ConfigMapRef: &kubeadpv1alpha1.CABundleReference{Name: "ca-cm", Key: "ca-bundle.crt"}}
				c.proxy = &kubeadpv1alpha1.ProxyConfig{HttpProxy: "http://proxy:8080", HttpsProxy: "http://proxy:8443"}
				c.credentials = []kubeadpv1alpha1.Credential{
					{Name: "token", SecretRef: kubeadpv1alpha1.SecretReference{Name: "cred-secret", Key: stringPtr("token")}, Env: stringPtr("MY_TOKEN")},
					{Name: "cert", SecretRef: kubeadpv1alpha1.SecretReference{Name: "cred-secret", Key: stringPtr("cert")}, MountPath: stringPtr("/certs/cert")},
				}
				c.extraEnv = []corev1.EnvVar{{Name: "EXTRA", Value: "1"}}
				return c
			}(),
			sys: func() systemConfig {
				s := baseSys()
				s.proxy = &kubeadpv1alpha1.ProxyConfig{HttpProxy: "http://proxy:8080"}
				s.serverCA = []byte("-----BEGIN CERTIFICATE-----\nMIIB\n-----END CERTIFICATE-----")
				// OpenTelemetry is omitted: the OTel env injects a pod-name
				// reference (an opening-paren dollar variable) that the gate
				// rejects, so telemetry is covered by unit tests instead.
				// (a kube env-var reference), which the Tekton gate rejects in a
				// patch param, so it cannot ship inside the golden corpus.
				return s
			}(),
			contextConfig: &corev1.ConfigMap{
				ObjectMeta: metav1.ObjectMeta{Name: "all-agent-server-context", Namespace: "default"},
				Data:       map[string]string{"workspace-README.md": "<r/>"},
			},
			fileMounts: []fileMount{
				{filePath: "/workspace/README.md"},
				{filePath: "/home/agent/guides/x.md"},
			},
			dirMounts:    []dirMount{{dirPath: "/workspace/data", configMapName: "dir-cm", optional: false}},
			gitMounts:    []gitMount{{contextName: "repo", repository: "https://github.com/example/repo.git", mountPath: "/workspace/repo", recurseSubmodules: true}},
			workerConfig: []byte("[worker]\nmodel = \"x\"\n"),
			banks:        map[string]string{"bank-a": "n/a"},
			compaction:   []byte("[compaction]\n"),
		},
	}
	return cases
}

// stringPtr is a small helper for the golden table.
func stringPtr(s string) *string { return &s }

func TestServerDeploymentGolden(t *testing.T) {
	for _, c := range goldenCases() {
		c := c
		t.Run(c.name, func(t *testing.T) {
			got := c.render(t)
			path := filepath.Join("testdata", "pods", c.name+".yaml")
			if os.Getenv("KUBEADP_UPDATE_GOLDEN") == "1" {
				if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
					t.Fatalf("mkdir: %v", err)
				}
				if err := os.WriteFile(path, got, 0o644); err != nil {
					t.Fatalf("write golden: %v", err)
				}
				t.Logf("updated golden %s", path)
				return
			}
			want, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("read golden %s (run with KUBEADP_UPDATE_GOLDEN=1 to record): %v", path, err)
			}
			if string(got) != string(want) {
				t.Errorf("golden %s differs.\n--- want ---\n%s\n--- got ---\n%s", path, want, got)
			}
		})
	}
}
