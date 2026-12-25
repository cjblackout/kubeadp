// Copyright Contributors to the kubeadp project

package controller

import (
	"crypto/sha1" //nolint:gosec // UUIDv5 is defined with SHA-1
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"path"
	"reflect"
	"sort"
	"strings"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/kubeadp"
	namesutil "github.com/cjblackout/kubeadp/internal/names"
)

const (
	// OrchestratorConfigMapSuffix is appended to the Agent name for the supervisor config ConfigMap.
	OrchestratorConfigMapSuffix = "-orchestrator-config"
	// OrchestratorConfigKey is the ConfigMap key of the supervisor configuration.
	OrchestratorConfigKey = "config.json"
	// OrchestratorConfigMountDir is where the supervisor configuration is mounted.
	OrchestratorConfigMountDir = "/etc/agent-orchestrate"
	// OrchestratorConfigHashAnnotationKey carries the supervisor configuration hash on the pod template.
	OrchestratorConfigHashAnnotationKey = "kubeadp.io/orchestrator-config-hash"
	// InstructionsHashAnnotationKey carries the instruction files hash on the pod template.
	InstructionsHashAnnotationKey = "kubeadp.io/instructions-hash"
	// InstructionsMountPath is where the instruction files are mounted read-only.
	InstructionsMountPath = "/etc/kubeadp-agent/instructions"
	// PreviewServiceSuffix is appended to the Agent name for the preview Service.
	PreviewServiceSuffix = "-preview"
	// DefaultA2APort is the default orchestrator listen port.
	DefaultA2APort int32 = 8002
	// DefaultWebTerminalPort is the default ttyd port.
	DefaultWebTerminalPort int32 = 8443
	// OrchestratorHomeDir is the HOME of an orchestrator (a subdirectory of the session volume).
	OrchestratorHomeDir = "/home/agent"

	orchestratorConfigVolume = "orchestrator-config"
	instructionsVolume       = "instructions"
	sessionsDirName          = "sessions"
	defaultSessionArgs       = "--dangerously-skip-permissions"
	// sessionRemoteControlFeature is the daemon capability that renders remote
	// control as its own session fields (remote_control/remote_name); an older
	// daemon that predates it still receives --remote-control in the args.
	sessionRemoteControlFeature = "session.remote_control"
)

// agentRole returns the role of an Agent (worker unless set otherwise).
func agentRole(agent *kubeadpv1alpha1.Agent) kubeadpv1alpha1.AgentRole {
	if agent.Spec.Role == kubeadpv1alpha1.AgentRoleOrchestrator {
		return kubeadpv1alpha1.AgentRoleOrchestrator
	}
	return kubeadpv1alpha1.AgentRoleWorker
}

// IsOrchestrator reports whether the Agent runs the orchestrator daemon.
func IsOrchestrator(agent *kubeadpv1alpha1.Agent) bool {
	return agentRole(agent) == kubeadpv1alpha1.AgentRoleOrchestrator
}

func orchestratorSpec(agent *kubeadpv1alpha1.Agent) *kubeadpv1alpha1.OrchestratorConfig {
	if agent.Spec.Orchestrator == nil {
		return &kubeadpv1alpha1.OrchestratorConfig{}
	}
	return agent.Spec.Orchestrator
}

func a2aEnabled(o *kubeadpv1alpha1.OrchestratorConfig) bool {
	return o.A2A == nil || o.A2A.Enabled == nil || *o.A2A.Enabled
}

// orchestratorPort is the listen port of the orchestrator API and A2A surface.
func orchestratorPort(agent *kubeadpv1alpha1.Agent) int32 {
	if a := orchestratorSpec(agent).A2A; a != nil && a.Port != 0 {
		return a.Port
	}
	return DefaultA2APort
}

func webTerminalPort(o *kubeadpv1alpha1.OrchestratorConfig) int32 {
	if o.WebTerminal != nil && o.WebTerminal.Port != 0 {
		return o.WebTerminal.Port
	}
	return DefaultWebTerminalPort
}

// OrchestratorConfigMapName returns the ConfigMap name of the supervisor configuration.
func OrchestratorConfigMapName(agentName string) string {
	return agentName + OrchestratorConfigMapSuffix
}

// PreviewServiceName returns the name of the preview Service.
func PreviewServiceName(agentName string) string {
	return agentName + PreviewServiceSuffix
}

// SessionWorkDir returns the workdir of a session inside the orchestrator pod.
func SessionWorkDir(workspaceDir, session string) string {
	return path.Join(workspaceDir, sessionsDirName, session)
}

// SessionID returns the session UUID: spec.sessionId or the UUIDv5 of the name.
func SessionID(s *kubeadpv1alpha1.AgentSession) string {
	if s.Spec.SessionID != "" {
		return strings.ToLower(s.Spec.SessionID)
	}
	// UUIDv5 in the DNS namespace.
	h := sha1.New() //nolint:gosec // UUIDv5 is defined with SHA-1
	h.Write([]byte{0x6b, 0xa7, 0xb8, 0x10, 0x9d, 0xad, 0x11, 0xd1, 0x80, 0xb4, 0x00, 0xc0, 0x4f, 0xd4, 0x30, 0xc8})
	h.Write([]byte(s.Name))
	b := h.Sum(nil)[:16]
	b[6] = b[6]&0x0f | 0x50
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

// SessionRemoteName returns the remote-control name of a session.
func SessionRemoteName(s *kubeadpv1alpha1.AgentSession) string {
	if s.Spec.RemoteName != "" {
		return s.Spec.RemoteName
	}
	return s.Spec.AgentRef.Name + "-" + s.Name
}

// sessionEngine returns the effective engine of the agent a session runs on.
// The Agent status records the engine the Agent controller resolved with
// ResolveEffectiveEngine (agent > worker default > template > cluster default),
// which covers an engine that comes from the AgentTemplate (agent.Spec.Engine
// is then nil); while the status is not populated yet the spec engine applies.
func sessionEngine(agent *kubeadpv1alpha1.Agent) kubeadpv1alpha1.AgentEngine {
	if agent == nil {
		return ""
	}
	if agent.Status.Engine != "" {
		return agent.Status.Engine
	}
	if agent.Spec.Engine != nil {
		return *agent.Spec.Engine
	}
	return ""
}

// sessionRemoteControlEnabled reports the effective remote-control state of a
// session: the spec override wins, otherwise it defaults to true for the
// Claude Code and Antigravity engines and is always off for OpenCode.
func sessionRemoteControlEnabled(agent *kubeadpv1alpha1.Agent, s *kubeadpv1alpha1.AgentSession) bool {
	if sessionEngine(agent) == kubeadpv1alpha1.AgentEngineOpenCode {
		return false
	}
	if s.Spec.RemoteControl != nil {
		return *s.Spec.RemoteControl
	}
	return true
}

// sessionRemoteControlStatus reports the deterministic remote-control state of a
// session from its spec and the agent's engine: NotSupported when the engine
// cannot do remote control (OpenCode), Off when it is switched off, and Pending
// when it is switched on but the daemon has not reported the connection yet.
// The daemon updates the entry to On or Unavailable and fills in Name and URL.
func sessionRemoteControlStatus(agent *kubeadpv1alpha1.Agent, s *kubeadpv1alpha1.AgentSession) *kubeadpv1alpha1.AgentSessionRemoteControlStatus {
	if sessionEngine(agent) == kubeadpv1alpha1.AgentEngineOpenCode {
		return &kubeadpv1alpha1.AgentSessionRemoteControlStatus{
			State:   kubeadpv1alpha1.RemoteControlStateNotSupported,
			Message: "Remote control is not supported by OpenCode",
		}
	}
	if s.Spec.RemoteControl != nil && !*s.Spec.RemoteControl {
		return &kubeadpv1alpha1.AgentSessionRemoteControlStatus{
			State: kubeadpv1alpha1.RemoteControlStateOff,
		}
	}
	return &kubeadpv1alpha1.AgentSessionRemoteControlStatus{
		State: kubeadpv1alpha1.RemoteControlStatePending,
	}
}

// stripRemoteControlArgs removes the --remote-control option from a list of
// session args, in both the two-token form (--remote-control <name>, where the
// value is removed as well) and the --remote-control=<name> form. A following
// option (a token starting with "-") is not the value and is kept.
func stripRemoteControlArgs(args []string) []string {
	out := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		switch {
		case args[i] == "--remote-control":
			if i+1 < len(args) && !strings.HasPrefix(args[i+1], "-") {
				i++ // drop the option's value as well
			}
		case strings.HasPrefix(args[i], "--remote-control="):
		default:
			out = append(out, args[i])
		}
	}
	return out
}

type supervisorGrants struct {
	ServiceAccount bool     `json:"serviceaccount,omitempty"`
	ROPaths        []string `json:"ro_paths,omitempty"`
	RWPaths        []string `json:"rw_paths,omitempty"`
	Env            []string `json:"env,omitempty"`
}

type supervisorSession struct {
	Name               string            `json:"name"`
	Workdir            string            `json:"workdir"`
	SessionID          string            `json:"session_id"`
	ClaudeArgs         []string          `json:"claude_args"`
	InstructionsFile   string            `json:"instructions_file,omitempty"`
	ReadinessPollSecs  *int32            `json:"readiness_poll_secs,omitempty"`
	HangTimeoutSecs    *int32            `json:"hang_timeout_secs,omitempty"`
	KillGraceSecs      *int32            `json:"kill_grace_secs,omitempty"`
	MaxCrashes         *int32            `json:"max_crashes,omitempty"`
	CrashWindowSecs    *int32            `json:"crash_window_secs,omitempty"`
	FailedCooldownSecs *int32            `json:"failed_cooldown_secs,omitempty"`
	Sandbox            *bool             `json:"sandbox,omitempty"`
	Grants             *supervisorGrants `json:"grants,omitempty"`
	Access             bool              `json:"access,omitempty"`
	RemoteControl      *bool             `json:"remote_control,omitempty"`
	RemoteName         string            `json:"remote_name,omitempty"`
	Env                map[string]string `json:"env,omitempty"`
}

type supervisorConfig struct {
	HeartbeatIntervalSecs *int32              `json:"heartbeat_interval_secs,omitempty"`
	StaleHeartbeatSecs    *int32              `json:"stale_heartbeat_secs,omitempty"`
	ShutdownGraceSecs     *int32              `json:"shutdown_grace_secs,omitempty"`
	DefaultSandbox        *bool               `json:"default_sandbox,omitempty"`
	ClaudeConfigDir       string              `json:"claude_config_dir,omitempty"`
	Sessions              []supervisorSession `json:"sessions"`
}

// renderSupervisorSession renders one AgentSession as a supervisor session entry.
// agent is the orchestrator Agent the session belongs to; it is used to resolve
// features such as per-run access tokens.
func renderSupervisorSession(agent *kubeadpv1alpha1.Agent, s *kubeadpv1alpha1.AgentSession, workspaceDir string) supervisorSession {
	return renderSupervisorSessionWithHindsight(agent, s, workspaceDir, "", false)
}

func renderSupervisorSessionWithHindsight(agent *kubeadpv1alpha1.Agent, s *kubeadpv1alpha1.AgentSession, workspaceDir, hindsightBank string, turnSync bool) supervisorSession {
	args := s.Spec.ClaudeArgs
	out := supervisorSession{
		Name: s.Name, Workdir: SessionWorkDir(workspaceDir, s.Name), SessionID: SessionID(s),
		ReadinessPollSecs: s.Spec.ReadinessPollSecs, HangTimeoutSecs: s.Spec.HangTimeoutSecs,
		KillGraceSecs: s.Spec.KillGraceSecs, MaxCrashes: s.Spec.MaxCrashes,
		CrashWindowSecs: s.Spec.CrashWindowSecs, FailedCooldownSecs: s.Spec.FailedCooldownSecs,
		Sandbox: s.Spec.Sandbox,
	}
	if AgentHasFeature(agent, sessionRemoteControlFeature) {
		// The daemon understands per-session remote control: it is rendered as
		// its own session fields and the engine adds its own option, so
		// --remote-control stays out of the args and the config hash is stable.
		enabled := sessionRemoteControlEnabled(agent, s)
		out.RemoteControl = &enabled
		out.RemoteName = SessionRemoteName(s)
		if len(args) == 0 {
			args = []string{defaultSessionArgs}
		}
	} else {
		// Older daemon that predates the feature: the option is rendered into
		// the args. When enabled (the default for the supported engines) it is
		// added exactly as before the feature existed, so an existing session's
		// config hash is unchanged; when switched off it is not added and is
		// removed from the given claudeArgs, so the option is really off.
		if sessionRemoteControlEnabled(agent, s) {
			if len(args) == 0 {
				args = []string{defaultSessionArgs, "--remote-control", SessionRemoteName(s)}
			}
		} else {
			args = stripRemoteControlArgs(args)
			if len(args) == 0 {
				args = []string{defaultSessionArgs}
			}
		}
	}
	out.ClaudeArgs = args
	// Access is only advertised when the daemon understands per-run access
	// tokens (feature `access.token`): an older daemon would otherwise parse
	// the field away and compute a config hash that never matches the
	// controller's, turning every reconcile into a re-apply.
	out.Access = accessEnabled(s.Spec.Access) && AgentHasFeature(agent, accessTokenFeature)
	if s.Spec.Instructions != nil {
		out.InstructionsFile = path.Join(InstructionsMountPath, sessionsDirName, s.Name+".md")
	}
	if g := s.Spec.Grants; g != nil {
		roPaths := append([]string(nil), g.ROPaths...)
		rwPaths := append([]string(nil), g.RWPaths...)
		env := append([]string(nil), g.Env...)
		out.Grants = &supervisorGrants{ServiceAccount: g.ServiceAccount, ROPaths: roPaths, RWPaths: rwPaths, Env: env}
	}
	if hindsightBank != "" {
		out.Env = map[string]string{
			"AGENT_RUN_HINDSIGHT_BANK": hindsightBank,
		}
	}
	if turnSync {
		if out.Env == nil {
			out.Env = map[string]string{}
		}
		out.Env["AGENT_RUN_HINDSIGHT_TURN_SYNC"] = "true"
	}
	return out
}

func sessionConfigHash(ss supervisorSession) string {
	b, _ := json.Marshal(ss)
	var raw any
	if err := json.Unmarshal(b, &raw); err != nil {
		return fmt.Sprintf("%x", sha256.Sum256(b))
	}
	canonical, _ := json.Marshal(raw)
	return fmt.Sprintf("%x", sha256.Sum256(canonical))
}

// SessionConfigHashWithHindsight is the sha256 hex of the canonical JSON of the rendered supervisor entry with explicit resolved Hindsight settings.
func SessionConfigHashWithHindsight(agent *kubeadpv1alpha1.Agent, s *kubeadpv1alpha1.AgentSession, workspaceDir, hindsightBank string, turnSync bool) string {
	return sessionConfigHash(renderSupervisorSessionWithHindsight(agent, s, workspaceDir, hindsightBank, turnSync))
}

// RenderSupervisorSession renders the supervisor configuration entry for a single AgentSession.
func RenderSupervisorSession(agent *kubeadpv1alpha1.Agent, s *kubeadpv1alpha1.AgentSession, workspaceDir string) any {
	return renderSupervisorSession(agent, s, workspaceDir)
}

// SessionConfigHash is the sha256 hex of the canonical JSON (sorted keys) of the rendered supervisor entry of a session.
func SessionConfigHash(agent *kubeadpv1alpha1.Agent, s *kubeadpv1alpha1.AgentSession, workspaceDir string) string {
	return sessionConfigHash(renderSupervisorSession(agent, s, workspaceDir))
}

// AgentHasFeature reports whether the Agent's worker status advertises the given feature flag.
func AgentHasFeature(agent *kubeadpv1alpha1.Agent, feature string) bool {
	if agent == nil || agent.Status.Worker == nil {
		return false
	}
	for _, f := range agent.Status.Worker.Features {
		if f == feature {
			return true
		}
	}
	return false
}

// SessionChangeClass classifies a change between two AgentSession specs.
type SessionChangeClass struct {
	Live            bool
	RequiresPodRoll bool
}

// ClassifySessionChange determines whether a change between old and new AgentSession
// can be applied live via the daemon API or requires an orchestrator pod roll.
func ClassifySessionChange(oldSess, newSess *kubeadpv1alpha1.AgentSession) SessionChangeClass {
	if oldSess == nil || newSess == nil {
		return SessionChangeClass{Live: true}
	}
	if !reflect.DeepEqual(oldSess.Spec.Repo, newSess.Spec.Repo) ||
		!reflect.DeepEqual(oldSess.Spec.Instructions, newSess.Spec.Instructions) {
		return SessionChangeClass{RequiresPodRoll: true}
	}
	return SessionChangeClass{Live: true}
}

// sessionRollRepo and sessionRollInstructions are the JSON forms of the
// roll-affecting parts of a session spec recorded in the session status.
type sessionRollRepo struct {
	URL    string `json:"url"`
	Ref    string `json:"ref"`
	Secret string `json:"secret,omitempty"`
}

type sessionRollInstructions struct {
	Name     string `json:"name"`
	Key      string `json:"key"`
	Optional bool   `json:"optional,omitempty"`
}

// encodeSessionRollSpec serializes the roll-affecting parts of a session spec
// into a compact status string. repo is "" for a bare session; instructions is ""
// when the session does not select a per-session instruction file.
func encodeSessionRollSpec(repo *kubeadpv1alpha1.SessionRepo, instructions *corev1.ConfigMapKeySelector) (repoStr, instructionsStr string) {
	if repo != nil {
		enc := sessionRollRepo{URL: repo.URL, Ref: repo.Ref}
		if repo.SecretRef != nil {
			enc.Secret = repo.SecretRef.Name
		}
		b, _ := json.Marshal(enc)
		repoStr = string(b)
	}
	if instructions != nil {
		enc := sessionRollInstructions{Name: instructions.Name, Key: instructions.Key}
		if instructions.Optional != nil {
			enc.Optional = *instructions.Optional
		}
		b, _ := json.Marshal(enc)
		instructionsStr = string(b)
	}
	return repoStr, instructionsStr
}

// decodeSessionRollSpec reconstructs the roll-affecting spec of a session from
// the status strings recorded on a previous live apply. It understands the JSON
// form written by the current controller and the legacy pipe-separated form
// written by older controllers, so an update of the controller does not read
// recorded specs as a change and roll the pod.
func decodeSessionRollSpec(repoStr, instructionsStr string) (*kubeadpv1alpha1.SessionRepo, *corev1.ConfigMapKeySelector) {
	var repo *kubeadpv1alpha1.SessionRepo
	if repoStr != "" {
		repo = decodeSessionRollRepo(repoStr)
	}
	var instructions *corev1.ConfigMapKeySelector
	if instructionsStr != "" {
		instructions = decodeSessionRollInstructions(instructionsStr)
	}
	return repo, instructions
}

func decodeSessionRollRepo(s string) *kubeadpv1alpha1.SessionRepo {
	if strings.HasPrefix(s, "{") {
		var enc sessionRollRepo
		if err := json.Unmarshal([]byte(s), &enc); err != nil {
			return nil
		}
		repo := &kubeadpv1alpha1.SessionRepo{URL: enc.URL, Ref: enc.Ref}
		if enc.Secret != "" {
			repo.SecretRef = &kubeadpv1alpha1.GitSecretReference{Name: enc.Secret}
		}
		return repo
	}
	// Legacy pipe-separated form.
	if parts := strings.Split(s, "|"); len(parts) == 3 {
		repo := &kubeadpv1alpha1.SessionRepo{URL: parts[0], Ref: parts[1]}
		if parts[2] != "" {
			repo.SecretRef = &kubeadpv1alpha1.GitSecretReference{Name: parts[2]}
		}
		return repo
	}
	return nil
}

func decodeSessionRollInstructions(s string) *corev1.ConfigMapKeySelector {
	if strings.HasPrefix(s, "{") {
		var enc sessionRollInstructions
		if err := json.Unmarshal([]byte(s), &enc); err != nil {
			return nil
		}
		optional := enc.Optional
		return &corev1.ConfigMapKeySelector{
			LocalObjectReference: corev1.LocalObjectReference{Name: enc.Name},
			Key:                  enc.Key, Optional: &optional,
		}
	}
	// Legacy pipe-separated form.
	if parts := strings.Split(s, "|"); len(parts) == 3 {
		optional := parts[2] == "1"
		return &corev1.ConfigMapKeySelector{
			LocalObjectReference: corev1.LocalObjectReference{Name: parts[0]},
			Key:                  parts[1], Optional: &optional,
		}
	}
	return nil
}

// sortedSessions returns the sessions ordered by name.
func sortedSessions(sessions []kubeadpv1alpha1.AgentSession) []kubeadpv1alpha1.AgentSession {
	out := append([]kubeadpv1alpha1.AgentSession(nil), sessions...)
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// RenderOrchestratorConfig renders the supervisor configuration (config.json).
func RenderOrchestratorConfig(agent *kubeadpv1alpha1.Agent, sessions []kubeadpv1alpha1.AgentSession, workspaceDir string) []byte {
	cfg := supervisorConfig{Sessions: []supervisorSession{}}
	if sv := orchestratorSpec(agent).Supervisor; sv != nil {
		cfg.HeartbeatIntervalSecs, cfg.StaleHeartbeatSecs, cfg.ShutdownGraceSecs = sv.HeartbeatIntervalSecs, sv.StaleHeartbeatSecs, sv.ShutdownGraceSecs
		cfg.DefaultSandbox, cfg.ClaudeConfigDir = sv.DefaultSandbox, sv.ClaudeConfigDir
	}
	if !AgentHasFeature(agent, kubeadp.FeatureSessionsApply) {
		for _, s := range sortedSessions(sessions) {
			cfg.Sessions = append(cfg.Sessions, renderSupervisorSession(agent, &s, workspaceDir))
		}
	}
	b, _ := json.MarshalIndent(cfg, "", "  ")
	return append(b, '\n')
}

// BuildOrchestratorConfigMap creates the ConfigMap holding the supervisor configuration.
func BuildOrchestratorConfigMap(agent *kubeadpv1alpha1.Agent, config []byte) *corev1.ConfigMap {
	return &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Name: OrchestratorConfigMapName(agent.Name), Namespace: agent.Namespace, Labels: getServerLabels(agent.Name)},
		Data:       map[string]string{OrchestratorConfigKey: string(config)},
	}
}

// ValidateSessionGrants applies the supervisor grants rules (SPEC 6.4) that the CRD enforces with CEL.
func ValidateSessionGrants(s *kubeadpv1alpha1.AgentSessionSpec) error {
	if s.Grants == nil {
		return nil
	}
	if s.Sandbox != nil && !*s.Sandbox {
		return fmt.Errorf("grants require sandbox=true")
	}
	for _, p := range append(append([]string{}, s.Grants.ROPaths...), s.Grants.RWPaths...) {
		if !strings.HasPrefix(p, "/") || p == "/" || strings.Contains(p, "..") ||
			p == "/proc" || strings.HasPrefix(p, "/proc/") || p == "/dev" || strings.HasPrefix(p, "/dev/") {
			return fmt.Errorf("grant path %q must be absolute and must not be /, /proc, /dev or contain ..", p)
		}
	}
	for _, e := range s.Grants.Env {
		name := strings.TrimSuffix(e, "*")
		if name == "" && e != "*" || strings.ContainsAny(name, " =*") {
			return fmt.Errorf("grant env %q must be a variable name with an optional trailing *", e)
		}
	}
	return nil
}

// instructionSources returns the projected sources for the instruction files.
func instructionSources(agent *kubeadpv1alpha1.Agent, sessions []kubeadpv1alpha1.AgentSession) []corev1.VolumeProjection {
	ins := orchestratorSpec(agent).Instructions
	var out []corev1.VolumeProjection
	src := func(name string, optional *bool, items ...corev1.KeyToPath) {
		out = append(out, corev1.VolumeProjection{ConfigMap: &corev1.ConfigMapProjection{
			LocalObjectReference: corev1.LocalObjectReference{Name: name}, Items: items, Optional: optional}})
	}
	if ins != nil && ins.Global != nil {
		src(ins.Global.Name, ins.Global.Optional, corev1.KeyToPath{Key: ins.Global.Key, Path: "global.md"})
	}
	var flat []corev1.KeyToPath
	for _, s := range sortedSessions(sessions) {
		dst := path.Join(sessionsDirName, s.Name+".md")
		switch {
		case s.Spec.Instructions != nil:
			src(s.Spec.Instructions.Name, s.Spec.Instructions.Optional, corev1.KeyToPath{Key: s.Spec.Instructions.Key, Path: dst})
		case ins != nil && ins.SessionsFrom != nil:
			flat = append(flat, corev1.KeyToPath{Key: "session-" + s.Name + ".md", Path: dst})
		}
	}
	if len(flat) > 0 {
		yes := true
		src(ins.SessionsFrom.Name, &yes, flat...)
	}
	return out
}

// buildSessionCloneInit builds the init container cloning a session repository
// into its workdir. Credentials reach git through a credential helper that reads
// env vars, never through .git/config or the URL.
func buildSessionCloneInit(s *kubeadpv1alpha1.AgentSession, image, workspaceDir string) corev1.Container {
	repo := s.Spec.Repo
	env := []corev1.EnvVar{
		{Name: "HOME", Value: DefaultHomeDir}, {Name: "GIT_TERMINAL_PROMPT", Value: "0"},
		{Name: "SESSION_DIR", Value: SessionWorkDir(workspaceDir, s.Name)},
		{Name: "REPO_URL", Value: repo.URL}, {Name: "REPO_REF", Value: repo.Ref},
	}
	if repo.SecretRef != nil {
		secret := func(env, key string) corev1.EnvVar {
			return corev1.EnvVar{Name: env, ValueFrom: &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{
				LocalObjectReference: corev1.LocalObjectReference{Name: repo.SecretRef.Name}, Key: key, Optional: boolPtr(true)}}}
		}
		env = append(env, secret("GIT_USERNAME", "username"), secret("GIT_PASSWORD", "password"),
			corev1.EnvVar{Name: "GIT_CONFIG_COUNT", Value: "1"},
			corev1.EnvVar{Name: "GIT_CONFIG_KEY_0", Value: "credential.helper"},
			corev1.EnvVar{Name: "GIT_CONFIG_VALUE_0", Value: `!f() { test "$1" = get && echo "username=$GIT_USERNAME" && echo "password=$GIT_PASSWORD"; }; f`})
	}
	script := `set -eu
[ -e "$SESSION_DIR/.git" ] && exit 0
mkdir -p "$(dirname "$SESSION_DIR")"
[ -e "$SESSION_DIR" ] && mv "$SESSION_DIR" "$SESSION_DIR.broken.$(date +%s)"
rm -rf "$SESSION_DIR.tmp"
if [ -n "$REPO_REF" ]; then git clone -q --branch "$REPO_REF" "$REPO_URL" "$SESSION_DIR.tmp"; else git clone -q "$REPO_URL" "$SESSION_DIR.tmp"; fi
mv "$SESSION_DIR.tmp" "$SESSION_DIR"`
	return corev1.Container{
		Name: sessionCloneInitName(s.Name), Image: image, ImagePullPolicy: inferImagePullPolicy(image),
		Command: []string{"sh", "-c", script}, Env: env, SecurityContext: defaultSecurityContext(),
		VolumeMounts: []corev1.VolumeMount{{Name: WorkspaceVolumeName, MountPath: workspaceDir}},
	}
}

// sessionCloneInitName is the name of the repo-clone init container of an
// orchestrator pod. It carries the session name, bounded to the 63-character
// DNS label limit with a deterministic hash suffix so two long session names
// stay distinct (the same derivation as the server uses for session names).
func sessionCloneInitName(sessionName string) string {
	return namesutil.Bounded("session-clone-" + sessionName)
}

// buildClearStaleLocksInit removes stale git locks left on the persistent
// volumes by a killed pod, and creates the workdirs of sessions without a repo.
func buildClearStaleLocksInit(image, workspaceDir string, bare []string) corev1.Container {
	script := fmt.Sprintf(`find %s %s -xdev -path '*/.git/*' \( -name '*.lock' -o -name locked \) -type f -delete 2>/dev/null || true`,
		shellQuote(workspaceDir), OrchestratorHomeDir)
	for _, d := range bare {
		script += "; mkdir -p " + shellQuote(d)
	}
	return corev1.Container{
		Name: "clear-stale-git-locks", Image: image, ImagePullPolicy: inferImagePullPolicy(image),
		Command: []string{"sh", "-c", script}, SecurityContext: defaultSecurityContext(),
		VolumeMounts: []corev1.VolumeMount{
			{Name: WorkspaceVolumeName, MountPath: workspaceDir},
			{Name: ServerSessionVolumeName, MountPath: OrchestratorHomeDir, SubPath: "home"},
		},
	}
}

func setEnv(env []corev1.EnvVar, vars ...corev1.EnvVar) []corev1.EnvVar {
	for _, v := range vars {
		replaced := false
		for i := range env {
			if env[i].Name == v.Name {
				env[i], replaced = v, true
			}
		}
		if !replaced {
			env = append(env, v)
		}
	}
	return env
}

// applyOrchestrator turns the worker Deployment built by BuildServerDeployment
// into the Deployment of an orchestrator: supervisor configuration, instruction
// files, session clones, A2A identity and the optional web terminal.
func applyOrchestrator(dep *appsv1.Deployment, agent *kubeadpv1alpha1.Agent, agentCfg agentConfig, sessions []kubeadpv1alpha1.AgentSession, configHash, instructionsHash string) {
	o := orchestratorSpec(agent)
	pod := &dep.Spec.Template.Spec
	main := &pod.Containers[0]
	ws := agentCfg.workspaceDir
	svc := ServerServiceName(agent.Name)
	port := orchestratorPort(agent)

	env := []corev1.EnvVar{
		{Name: "HOME", Value: OrchestratorHomeDir}, {Name: "KUBEADP_SANDBOX_HOME", Value: OrchestratorHomeDir},
		{Name: "KUBEADP_AGENT_NAME", Value: agent.Name},
		{Name: "CLAUDE_DEFAULT_SESSION", Value: "0"},
		{Name: "AGENT_ORCHESTRATE_CONFIG", Value: path.Join(OrchestratorConfigMountDir, OrchestratorConfigKey)},
		{Name: "AGENT_ORCHESTRATE_LISTEN", Value: fmt.Sprintf("0.0.0.0:%d", port)},
	}
	if a2aEnabled(o) {
		env = append(env,
			corev1.EnvVar{Name: "A2A_SELF_NAME", ValueFrom: &corev1.EnvVarSource{FieldRef: &corev1.ObjectFieldSelector{FieldPath: "metadata.name"}}},
			corev1.EnvVar{Name: "A2A_SELF_PREFIX", Value: svc},
			corev1.EnvVar{Name: "KUBEADP_A2A_URL", Value: fmt.Sprintf("http://%s.%s.svc:%d", svc, agent.Namespace, port)})
	}
	// The orchestrator runs every session on the Agent's resolved engine (the
	// same resolution the worker path uses). It is always passed, regardless
	// of whether a supervisor block is present, so a session can never fall
	// back to a different engine's binary.
	env = append(env, corev1.EnvVar{Name: "AGENT_ORCHESTRATE_DEFAULT_SESSION_ENGINE", Value: agentCfg.resolveDefaultEngine()})
	if sv := o.Supervisor; sv != nil {
		if sv.ClaudeSessionArgs != "" {
			env = append(env, corev1.EnvVar{Name: "CLAUDE_SESSION_ARGS", Value: sv.ClaudeSessionArgs})
		}
		if sv.LegacySessionPrefix != "" {
			env = append(env, corev1.EnvVar{Name: "CLAUDE_LEGACY_SESSION_PREFIX", Value: sv.LegacySessionPrefix})
		}
	}
	main.Env = setEnv(main.Env, env...)
	main.VolumeMounts = append(main.VolumeMounts,
		corev1.VolumeMount{Name: ServerSessionVolumeName, MountPath: OrchestratorHomeDir, SubPath: "home"},
		corev1.VolumeMount{Name: orchestratorConfigVolume, MountPath: OrchestratorConfigMountDir, ReadOnly: true})
	pod.Volumes = append(pod.Volumes, corev1.Volume{Name: orchestratorConfigVolume, VolumeSource: corev1.VolumeSource{
		ConfigMap: &corev1.ConfigMapVolumeSource{LocalObjectReference: corev1.LocalObjectReference{Name: OrchestratorConfigMapName(agent.Name)}}}})

	if src := instructionSources(agent, sessions); len(src) > 0 {
		pod.Volumes = append(pod.Volumes, corev1.Volume{Name: instructionsVolume, VolumeSource: corev1.VolumeSource{Projected: &corev1.ProjectedVolumeSource{Sources: src}}})
		main.VolumeMounts = append(main.VolumeMounts, corev1.VolumeMount{Name: instructionsVolume, MountPath: InstructionsMountPath, ReadOnly: true})
	}

	if o.WebTerminal != nil && o.WebTerminal.Enabled {
		wp := webTerminalPort(o)
		if len(main.Command) > 2 {
			main.Command[2] = fmt.Sprintf("ttyd -W -p %d bash >/dev/null 2>&1 & %s", wp, main.Command[2])
		}
		main.Ports = append(main.Ports, corev1.ContainerPort{Name: "web", ContainerPort: wp, Protocol: corev1.ProtocolTCP})
	}

	// Init containers: stale locks first, session clones last (after repo-sync).
	// When sessions.apply is active, bare sessions are managed live via API and must not alter
	// the Deployment pod template (which would roll the orchestrator pod).
	liveApply := AgentHasFeature(agent, kubeadp.FeatureSessionsApply)
	var bare []string
	var clones []corev1.Container
	for _, s := range sortedSessions(sessions) {
		if s.Spec.Repo == nil {
			if !liveApply {
				bare = append(bare, SessionWorkDir(ws, s.Name))
			}
			continue
		}
		clones = append(clones, buildSessionCloneInit(&s, agentCfg.kubeadpImage, ws))
	}
	pod.InitContainers = append(append([]corev1.Container{buildClearStaleLocksInit(agentCfg.kubeadpImage, ws, bare)}, pod.InitContainers...), clones...)

	// The supervisor drains its sessions on SIGTERM before the kernel kills the container.
	grace := int64(60)
	pod.TerminationGracePeriodSeconds = &grace

	if dep.Spec.Template.Annotations == nil {
		dep.Spec.Template.Annotations = map[string]string{}
	}
	dep.Spec.Template.Annotations[OrchestratorConfigHashAnnotationKey] = configHash
	if instructionsHash != "" {
		dep.Spec.Template.Annotations[InstructionsHashAnnotationKey] = instructionsHash
	}
}

// applyWorkerInstructions mounts the user-owned global instruction ConfigMap
// read-only at /etc/kubeadp-agent/instructions for a worker Agent, mirroring the
// orchestrator's instruction mount so the worker daemon reads global.md there.
func applyWorkerInstructions(dep *appsv1.Deployment, agent *kubeadpv1alpha1.Agent) {
	ins := agent.Spec.Instructions
	if ins == nil || ins.Global == nil {
		return
	}
	pod := &dep.Spec.Template.Spec
	main := &pod.Containers[0]
	proj := corev1.VolumeProjection{ConfigMap: &corev1.ConfigMapProjection{
		LocalObjectReference: corev1.LocalObjectReference{Name: ins.Global.Name},
		Items:                []corev1.KeyToPath{{Key: ins.Global.Key, Path: "global.md"}},
		Optional:             ins.Global.Optional,
	}}
	pod.Volumes = append(pod.Volumes, corev1.Volume{Name: instructionsVolume, VolumeSource: corev1.VolumeSource{Projected: &corev1.ProjectedVolumeSource{Sources: []corev1.VolumeProjection{proj}}}})
	main.VolumeMounts = append(main.VolumeMounts, corev1.VolumeMount{Name: instructionsVolume, MountPath: InstructionsMountPath, ReadOnly: true})
}

// orchestratorServiceExtras adds the orchestrator labels and ports to the Agent Service.
func orchestratorServiceExtras(svc *corev1.Service, agent *kubeadpv1alpha1.Agent) {
	o := orchestratorSpec(agent)
	if o.A2A != nil {
		for k, v := range o.A2A.Labels {
			svc.Labels[k] = v
		}
	}
	if o.WebTerminal != nil && o.WebTerminal.Enabled {
		wp := webTerminalPort(o)
		svc.Spec.Ports = append(svc.Spec.Ports, corev1.ServicePort{Name: "web", Port: wp, TargetPort: intstr.FromInt32(wp), Protocol: corev1.ProtocolTCP})
	}
}

// BuildPreviewService creates the Service exposing the preview port range, or nil.
func BuildPreviewService(agent *kubeadpv1alpha1.Agent) *corev1.Service {
	p := orchestratorSpec(agent).Preview
	if p == nil {
		return nil
	}
	var ports []corev1.ServicePort
	for n := p.PortStart; n <= p.PortEnd; n++ {
		ports = append(ports, corev1.ServicePort{Name: fmt.Sprintf("p%d", n), Port: n, TargetPort: intstr.FromInt32(n), Protocol: corev1.ProtocolTCP})
	}
	return &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{Name: PreviewServiceName(agent.Name), Namespace: agent.Namespace, Labels: getServerLabels(agent.Name)},
		Spec:       corev1.ServiceSpec{Type: corev1.ServiceTypeClusterIP, Selector: map[string]string{AgentLabelKey: agent.Name}, Ports: ports},
	}
}
