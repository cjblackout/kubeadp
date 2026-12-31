// Copyright Contributors to the kubeadp project

package controller

import (
	"strings"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
)

// rcAgent builds an orchestrator Agent with the given engine and worker
// features to drive the per-session remote-control render.
func rcAgent(engine *kubeadpv1alpha1.AgentEngine, features ...string) *kubeadpv1alpha1.Agent {
	return &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "orch", Namespace: "default"},
		Spec:       kubeadpv1alpha1.AgentSpec{Hosts: []kubeadpv1alpha1.AgentHost{kubeadpv1alpha1.AgentHostSessions}, Engine: engine},
		Status:     kubeadpv1alpha1.AgentStatus{Worker: &kubeadpv1alpha1.WorkerStatus{Features: features}},
	}
}

func rcSession(remoteControl *bool) *kubeadpv1alpha1.AgentSession {
	return &kubeadpv1alpha1.AgentSession{
		ObjectMeta: metav1.ObjectMeta{Name: "s1", Namespace: "default"},
		Spec: kubeadpv1alpha1.AgentSessionSpec{
			AgentRef:      kubeadpv1alpha1.LocalAgentReference{Name: "orch"},
			RemoteControl: remoteControl,
		},
	}
}

func claudeEnginePtr() *kubeadpv1alpha1.AgentEngine {
	e := kubeadpv1alpha1.AgentEngineClaudeCode
	return &e
}

func antigravityEnginePtr() *kubeadpv1alpha1.AgentEngine {
	e := kubeadpv1alpha1.AgentEngineAntigravity
	return &e
}

func opencodeEnginePtr() *kubeadpv1alpha1.AgentEngine {
	e := kubeadpv1alpha1.AgentEngineOpenCode
	return &e
}

func hasRemoteControlInArgs(args []string) bool {
	for _, a := range args {
		if a == "--remote-control" || strings.HasPrefix(a, "--remote-control=") {
			return true
		}
	}
	return false
}

func TestRenderSupervisorSession_RemoteControl(t *testing.T) {
	// 1. Feature present, Claude Code, no spec override: enabled, the name is
	//    rendered and the option stays out of the args (the engine adds it).
	got := renderSupervisorSession(rcAgent(claudeEnginePtr(), sessionRemoteControlFeature), rcSession(nil), "/workspace")
	if got.RemoteControl == nil || !*got.RemoteControl {
		t.Fatalf("claude: want RemoteControl=true, got %v", got.RemoteControl)
	}
	if got.RemoteName != "orch-s1" {
		t.Fatalf("claude: want RemoteName orch-s1, got %q", got.RemoteName)
	}
	if hasRemoteControlInArgs(got.ClaudeArgs) {
		t.Fatalf("claude: --remote-control must not be in the args, got %v", got.ClaudeArgs)
	}
	if len(got.ClaudeArgs) != 1 || got.ClaudeArgs[0] != defaultSessionArgs {
		t.Fatalf("claude: want only the default args, got %v", got.ClaudeArgs)
	}

	// 2. Feature present, Claude Code, spec false: disabled.
	off := false
	got = renderSupervisorSession(rcAgent(claudeEnginePtr(), sessionRemoteControlFeature), rcSession(&off), "/workspace")
	if got.RemoteControl == nil || *got.RemoteControl {
		t.Fatalf("claude spec=false: want RemoteControl=false, got %v", got.RemoteControl)
	}

	// 3. Feature present, OpenCode: never enabled, regardless of the spec.
	on := true
	got = renderSupervisorSession(rcAgent(opencodeEnginePtr(), sessionRemoteControlFeature), rcSession(&on), "/workspace")
	if got.RemoteControl == nil || *got.RemoteControl {
		t.Fatalf("opencode: want RemoteControl=false, got %v", got.RemoteControl)
	}

	// 4. Feature present, Antigravity, no spec override: enabled.
	got = renderSupervisorSession(rcAgent(antigravityEnginePtr(), sessionRemoteControlFeature), rcSession(nil), "/workspace")
	if got.RemoteControl == nil || !*got.RemoteControl {
		t.Fatalf("antigravity: want RemoteControl=true, got %v", got.RemoteControl)
	}

	// 5. Feature absent (an older daemon): RemoteControl is not rendered and the
	//    option is kept in the args, exactly as before the feature existed.
	got = renderSupervisorSession(rcAgent(claudeEnginePtr()), rcSession(nil), "/workspace")
	if got.RemoteControl != nil {
		t.Fatalf("older daemon: want RemoteControl nil, got %v", got.RemoteControl)
	}
	want := []string{defaultSessionArgs, "--remote-control", "orch-s1"}
	if len(got.ClaudeArgs) != len(want) {
		t.Fatalf("older daemon: want args %v, got %v", want, got.ClaudeArgs)
	}
	for i, w := range want {
		if got.ClaudeArgs[i] != w {
			t.Fatalf("older daemon: want args %v, got %v", want, got.ClaudeArgs)
		}
	}

	// 6. Feature absent, spec false, empty claudeArgs: the option is not added
	//    and the default args remain.
	got = renderSupervisorSession(rcAgent(claudeEnginePtr()), rcSession(&off), "/workspace")
	if got.RemoteControl != nil {
		t.Fatalf("older daemon spec=false: want RemoteControl nil, got %v", got.RemoteControl)
	}
	if len(got.ClaudeArgs) != 1 || got.ClaudeArgs[0] != defaultSessionArgs {
		t.Fatalf("older daemon spec=false: want args %v, got %v", []string{defaultSessionArgs}, got.ClaudeArgs)
	}

	// 7. Feature absent, spec false, the given claudeArgs carry the option: it
	//    is removed, in both the two-token and the = form.
	s2 := rcSession(&off)
	s2.Spec.ClaudeArgs = []string{"--model", "some/model", "--remote-control", "given-name", "--remote-control=other", "--headless"}
	got = renderSupervisorSession(rcAgent(claudeEnginePtr()), s2, "/workspace")
	want = []string{"--model", "some/model", "--headless"}
	if len(got.ClaudeArgs) != len(want) {
		t.Fatalf("older daemon spec=false given args: want %v, got %v", want, got.ClaudeArgs)
	}
	for i, w := range want {
		if got.ClaudeArgs[i] != w {
			t.Fatalf("older daemon spec=false given args: want %v, got %v", want, got.ClaudeArgs)
		}
	}

	// 7b. Feature absent, spec false: a --remote-control followed by another
	//     option does not swallow that option, and a trailing --remote-control
	//     without a value is removed on its own.
	s3 := rcSession(&off)
	s3.Spec.ClaudeArgs = []string{"--model", "some/model", "--remote-control", "--verbose", "--remote-control"}
	got = renderSupervisorSession(rcAgent(claudeEnginePtr()), s3, "/workspace")
	want = []string{"--model", "some/model", "--verbose"}
	if len(got.ClaudeArgs) != len(want) {
		t.Fatalf("older daemon spec=false option after flag: want %v, got %v", want, got.ClaudeArgs)
	}
	for i, w := range want {
		if got.ClaudeArgs[i] != w {
			t.Fatalf("older daemon spec=false option after flag: want %v, got %v", want, got.ClaudeArgs)
		}
	}

	// 8. Feature absent, engine OpenCode (via the Agent status, as resolved from
	//    the AgentTemplate): the option is not added.
	ocTmpl := rcAgent(nil)
	ocTmpl.Status.Engine = kubeadpv1alpha1.AgentEngineOpenCode
	got = renderSupervisorSession(ocTmpl, rcSession(&on), "/workspace")
	if hasRemoteControlInArgs(got.ClaudeArgs) {
		t.Fatalf("older daemon opencode via status: --remote-control must not be in the args, got %v", got.ClaudeArgs)
	}

	// 9. Feature present, engine only known via the Agent status (an
	//    AgentTemplate agent): the session is enabled from the status engine.
	agTmpl := rcAgent(nil, sessionRemoteControlFeature)
	agTmpl.Status.Engine = kubeadpv1alpha1.AgentEngineAntigravity
	got = renderSupervisorSession(agTmpl, rcSession(nil), "/workspace")
	if got.RemoteControl == nil || !*got.RemoteControl {
		t.Fatalf("antigravity via status: want RemoteControl=true, got %v", got.RemoteControl)
	}
	if got.RemoteName != "orch-s1" {
		t.Fatalf("antigravity via status: want RemoteName orch-s1, got %q", got.RemoteName)
	}
}

func TestStripRemoteControlArgs(t *testing.T) {
	cases := []struct {
		name string
		in   []string
		want []string
	}{
		{"value is dropped with the flag", []string{"--remote-control", "name", "--headless"}, []string{"--headless"}},
		{"an option after the flag is not the value", []string{"--model", "m", "--remote-control", "--verbose", "--remote-control"}, []string{"--model", "m", "--verbose"}},
		{"a single-dash option after the flag is kept", []string{"--remote-control", "-x"}, []string{"-x"}},
		{"the = form is removed on its own", []string{"--model", "m", "--remote-control=given"}, []string{"--model", "m"}},
		{"a trailing flag without a value is removed on its own", []string{"--keep", "--remote-control"}, []string{"--keep"}},
		{"nothing to strip", []string{"--model", "m"}, []string{"--model", "m"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := stripRemoteControlArgs(c.in)
			if len(got) != len(c.want) {
				t.Fatalf("want %v, got %v", c.want, got)
			}
			for i := range c.want {
				if got[i] != c.want[i] {
					t.Fatalf("want %v, got %v", c.want, got)
				}
			}
		})
	}
}

func TestSessionRemoteControlStatus(t *testing.T) {
	// OpenCode: never supported, regardless of the spec.
	on := true
	got := sessionRemoteControlStatus(rcAgent(opencodeEnginePtr()), rcSession(&on))
	if got.State != kubeadpv1alpha1.RemoteControlStateNotSupported {
		t.Fatalf("opencode: want NotSupported, got %q", got.State)
	}
	if got.Name != "" || got.URL != "" {
		t.Fatalf("opencode: name/url must be empty, got %q/%q", got.Name, got.URL)
	}

	// OpenCode via the Agent status (an AgentTemplate agent, spec engine nil):
	// still NotSupported.
	ocTmpl := rcAgent(nil)
	ocTmpl.Status.Engine = kubeadpv1alpha1.AgentEngineOpenCode
	got = sessionRemoteControlStatus(ocTmpl, rcSession(&on))
	if got.State != kubeadpv1alpha1.RemoteControlStateNotSupported {
		t.Fatalf("opencode via status: want NotSupported, got %q", got.State)
	}

	// A supported engine, spec false: Off.
	off := false
	got = sessionRemoteControlStatus(rcAgent(claudeEnginePtr()), rcSession(&off))
	if got.State != kubeadpv1alpha1.RemoteControlStateOff {
		t.Fatalf("claude spec=false: want Off, got %q", got.State)
	}

	// A supported engine, no override: Pending, with name/url empty until the
	// daemon reports the connection.
	got = sessionRemoteControlStatus(rcAgent(antigravityEnginePtr()), rcSession(nil))
	if got.State != kubeadpv1alpha1.RemoteControlStatePending {
		t.Fatalf("antigravity default: want Pending, got %q", got.State)
	}
	if got.Name != "" || got.URL != "" {
		t.Fatalf("pending: name/url must be empty until known, got %q/%q", got.Name, got.URL)
	}

	// A supported engine known only via the Agent status (an AgentTemplate
	// agent, spec engine nil): still Pending, not NotSupported.
	ccTmpl := rcAgent(nil)
	ccTmpl.Status.Engine = kubeadpv1alpha1.AgentEngineClaudeCode
	got = sessionRemoteControlStatus(ccTmpl, rcSession(nil))
	if got.State != kubeadpv1alpha1.RemoteControlStatePending {
		t.Fatalf("claude via status: want Pending, got %q", got.State)
	}
}

func TestRenderSupervisorSession_Model(t *testing.T) {
	s := rcSession(nil)
	s.Spec.Model = "sonnet"
	if got := renderSupervisorSession(rcAgent(claudeEnginePtr(), sessionModelFeature), s, "/workspace"); got.Model != "sonnet" {
		t.Fatalf("model = %q, want sonnet", got.Model)
	}
	if got := renderSupervisorSession(rcAgent(claudeEnginePtr()), s, "/workspace"); got.Model != "" {
		t.Fatalf("a daemon without the feature got the model %q", got.Model)
	}
}
