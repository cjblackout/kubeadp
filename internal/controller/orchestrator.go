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
	// sessionModelFeature is the daemon capability that reads the model of a session.
	sessionModelFeature = "session.model"
)

// IsOrchestrator reports whether the Agent hosts sessions.
// Kept as a thin wrapper around HostsSessions so existing orchestrator helpers
// keep reading cleanly without checking the removed role field.
func IsOrchestrator(agent *kubeadpv1alpha1.Agent) bool {
	return HostsSessions(agent)
}

func orchestratorSpec(agent *kubeadpv1alpha1.Agent) *kubeadpv1alpha1.OrchestratorConfig {
	return sessionsConfig(agent)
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

// OrchestratorConfigMapName returns the ConfigMap name of the supervisor configuration.
func OrchestratorConfigMapName(agentName string) string {
	return agentName + OrchestratorConfigMapSuffix
}

// PreviewServiceName returns the name of the preview Service.
func PreviewServiceName(agentName string) string {
	return agentName + PreviewServiceSuffix
}

// SessionID returns the id of the engine conversation: spec.sessionId, or a
// UUIDv5 of the id of the session (of the name for a session of 2026.12.1).
func SessionID(s *kubeadpv1alpha1.AgentSession) string {
	if s.Spec.SessionID != "" {
		return strings.ToLower(s.Spec.SessionID)
	}
	// UUIDv5 in the DNS namespace.
	h := sha1.New() //nolint:gosec // UUIDv5 is defined with SHA-1
	h.Write([]byte{0x6b, 0xa7, 0xb8, 0x10, 0x9d, 0xad, 0x11, 0xd1, 0x80, 0xb4, 0x00, 0xc0, 0x4f, 0xd4, 0x30, 0xc8})
	if sessionHasProjectFolder(s) {
		h.Write([]byte(s.Status.ID))
	} else {
		h.Write([]byte(s.Name))
	}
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
	ROPaths []string `json:"ro_paths,omitempty"`
	RWPaths []string `json:"rw_paths,omitempty"`
	Env     []string `json:"env,omitempty"`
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
	AcceptTerms        *bool             `json:"accept_terms,omitempty"`
	Model              string            `json:"model,omitempty"`
	Env                map[string]string `json:"env,omitempty"`

	Repository *supervisorRepository `json:"repository,omitempty"`
}

// supervisorRepository is the repository the daemon creates for a session.
type supervisorRepository struct {
	Key        string `json:"key"`
	Branch     string `json:"branch"`
	BaseBranch string `json:"base_branch,omitempty"`
}

type supervisorEngineTerms struct {
	DataSharing bool `json:"data_sharing"`
}

type supervisorConfig struct {
	HeartbeatIntervalSecs *int32                 `json:"heartbeat_interval_secs,omitempty"`
	StaleHeartbeatSecs    *int32                 `json:"stale_heartbeat_secs,omitempty"`
	ShutdownGraceSecs     *int32                 `json:"shutdown_grace_secs,omitempty"`
	DefaultSandbox        *bool                  `json:"default_sandbox,omitempty"`
	EngineTerms           *supervisorEngineTerms `json:"engine_terms,omitempty"`
	Sessions              []supervisorSession    `json:"sessions"`
}

// renderSupervisorSession renders one AgentSession as a supervisor session entry.
// agent is the orchestrator Agent the session belongs to; it is used to resolve
// features such as per-run access tokens.
func renderSupervisorSession(agent *kubeadpv1alpha1.Agent, s *kubeadpv1alpha1.AgentSession, workspaceDir string) supervisorSession {
	return renderSupervisorSessionWithHindsight(agent, s, workspaceDir, SessionHindsightResolved{})
}

func renderSupervisorSessionWithHindsight(agent *kubeadpv1alpha1.Agent, s *kubeadpv1alpha1.AgentSession, workspaceDir string, hindsight SessionHindsightResolved) supervisorSession {
	args := s.Spec.ClaudeArgs
	out := supervisorSession{
		Name: s.Name, Workdir: SessionWorkDir(workspaceDir, s), SessionID: SessionID(s),
		Repository:        sessionRepository(s),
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
	// Absent means accepted, so only a refusal is rendered and the config hash
	// of every other session stays the same.
	if s.Spec.AcceptTerms != nil && !*s.Spec.AcceptTerms {
		out.AcceptTerms = s.Spec.AcceptTerms
	}
	// Rendered only for a daemon that knows the field: another one would drop it
	// and never report the config hash the controller expects.
	if AgentHasFeature(agent, sessionModelFeature) {
		out.Model = s.Spec.Model
	}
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
		out.Grants = &supervisorGrants{ROPaths: roPaths, RWPaths: rwPaths, Env: env}
	}
	if env := hindsight.env(); len(env) > 0 {
		out.Env = env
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
func SessionConfigHashWithHindsight(agent *kubeadpv1alpha1.Agent, s *kubeadpv1alpha1.AgentSession, workspaceDir string, hindsight SessionHindsightResolved) string {
	return sessionConfigHash(renderSupervisorSessionWithHindsight(agent, s, workspaceDir, hindsight))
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
	return RenderOrchestratorConfigWithTerms(agent, sessions, workspaceDir, agent.Spec.EngineTerms)
}

// RenderOrchestratorConfigWithTerms renders the supervisor configuration
// (config.json) with the effective (template-merged) engineTerms declaration.
func RenderOrchestratorConfigWithTerms(agent *kubeadpv1alpha1.Agent, sessions []kubeadpv1alpha1.AgentSession, workspaceDir string, engineTerms *kubeadpv1alpha1.EngineTermsConfig) []byte {
	cfg := supervisorConfig{Sessions: []supervisorSession{}}
	if sv := orchestratorSpec(agent).Supervisor; sv != nil {
		cfg.HeartbeatIntervalSecs, cfg.StaleHeartbeatSecs, cfg.ShutdownGraceSecs = sv.HeartbeatIntervalSecs, sv.StaleHeartbeatSecs, sv.ShutdownGraceSecs
		cfg.DefaultSandbox = sv.DefaultSandbox
	}
	if engineTerms != nil {
		cfg.EngineTerms = &supervisorEngineTerms{
			DataSharing: engineTerms.DataSharing,
		}
	}
	if !AgentHasFeature(agent, kubeadp.FeatureSessionsApply) {
		for _, s := range sortedSessions(sessions) {
			if sessionWaitsForFolder(&s) {
				continue
			}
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
	for _, s := range sortedSessions(sessions) {
		dst := path.Join(sessionsDirName, s.Name+".md")
		if s.Spec.Instructions != nil {
			src(s.Spec.Instructions.Name, s.Spec.Instructions.Optional, corev1.KeyToPath{Key: s.Spec.Instructions.Key, Path: dst})
		}
	}
	return out
}

// sessionCloneScript is the shell of the session-clone init container. It
// runs with the env vars SESSION_DIR, REPO_URL and REPO_REF (the credential
// helper of a private repository is provided separately) and keeps the
// repository of SESSION_DIR in step with them:
//
//   - a workdir that is still comparable to the setting is only compared,
//     never repaired: the same address and the recorded ref are left
//     untouched (a clone cut off in the middle cannot reach the workdir,
//     the fresh clone is moved in); a workdir with no recorded address is
//     not a clone of the repository and is moved aside as .broken after the
//     new clone is made;
//   - a clone from before the marker (2026.12.x) records the requested ref
//     and touches nothing: nobody changed anything;
//   - a changed ref is fetched and checked out only when nothing can be
//     lost (no uncommitted changes, no untracked files, no commit that no
//     remote branch has, also not on the local branch the switch would
//     reset); otherwise nothing is changed and the note file names the
//     reason and the way out;
//   - a changed repository address clones the new repository before the old
//     workdir is moved aside in the same directory (named with the time,
//     never deleted), so a failed clone never leaves the session without
//     its workdir; the user part of an address is stripped before it is
//     written anywhere;
//   - a fresh workdir is cloned; a URL that starts with '-' is protected
//     from being read as a git option.
//
// The outcomes that change something are written as facts separated by
// "; " to the note file SESSION_DIR.kubeadp-repo-note: "moved-aside
// <kept> <old-url>" (the latest record, kept across the later notes of a
// ref change because the kept folder keeps existing) and "ref-blocked
// <reason and way out>" or "ref-applied <ref>" (the latest note wins).
const sessionCloneScript = `set -eu

NOTE="$SESSION_DIR.` + sessionCloneNoteFile + `"
NOW="$(date -u +%Y%m%dT%H%M%S)-$$"

# A failed clone must not leave a half-clone behind.
trap 'rm -rf "$SESSION_DIR.tmp"' EXIT

# The record of a moved-aside repository survives the later notes of a ref
# change (the kept folder keeps existing); it is kept as the first fact.
EXIST_NOTE="$(cat "$NOTE" 2>/dev/null || true)"
MOVED=""
case "$EXIST_NOTE" in "moved-aside "*) MOVED="${EXIST_NOTE%%;*}";; esac

# write_note FACT writes FACT (the note of a ref change) next to the
# moved-aside record when there is one; FACT "" writes the record alone.
write_note() {
  if [ -n "$MOVED" ]; then
    if [ -n "$1" ]; then
      printf '%s; %s\n' "$MOVED" "$1" > "$NOTE"
    else
      printf '%s\n' "$MOVED" > "$NOTE"
    fi
  elif [ -n "$1" ]; then
    printf '%s\n' "$1" > "$NOTE"
  fi
}

# strip_user removes the user part of an address that can carry credentials
# (http(s)://user:token@host/...); the result is what may be written into
# the note, the conditions and the events.
strip_user() {
  case "$1" in
    http://*|https://*|ssh://*|file://*)
      case "$1" in *@*) printf '%s' "${1#*@}" ;; *) printf '%s' "$1" ;; esac ;;
    *) printf '%s' "$1" ;;
  esac
}

# The default branch of the remote at $1, as short name ("" when unknown).
default_branch() {
  DEF="$(git -C "$1" symbolic-ref --quiet --short refs/remotes/origin/HEAD 2>/dev/null || true)"
  printf '%s' "${DEF#origin/}"
}

# clone_tmp clones the repository to $SESSION_DIR.tmp; a failed clone leaves
# the workdir alone and fails the start (the init container is retried).
clone_tmp() {
  mkdir -p "$(dirname "$SESSION_DIR")"
  rm -rf "$SESSION_DIR.tmp"
  if [ -n "$REPO_REF" ]; then
    git -c advice.detachedHead=false clone -q --branch "$REPO_REF" -- "$REPO_URL" "$SESSION_DIR.tmp" || return 1
  else
    git -c advice.detachedHead=false clone -q -- "$REPO_URL" "$SESSION_DIR.tmp" || return 1
  fi
  git -C "$SESSION_DIR.tmp" config kubeadp.appliedRef "$REPO_REF"
}

# move_new_in puts the fresh clone in SESSION_DIR, keeping an existing
# workdir that is not a clone of the repository.
move_new_in() {
  [ -e "$SESSION_DIR" ] && mv "$SESSION_DIR" "$SESSION_DIR.broken.$NOW"
  mv "$SESSION_DIR.tmp" "$SESSION_DIR"
}

if [ -d "$SESSION_DIR/.git" ]; then
  REC_URL="$(git -C "$SESSION_DIR" config --get remote.origin.url 2>/dev/null || true)"
  if [ -n "$REC_URL" ] && [ "$REC_URL" != "$REPO_URL" ]; then
    # A changed address: clone the new repository first, so a failed clone
    # never leaves the session without its workdir.
    clone_tmp
    KEPT="$SESSION_DIR.kept.$NOW"
    mv "$SESSION_DIR" "$KEPT"
    MOVED="moved-aside $KEPT $(strip_user "$REC_URL")"
    write_note ""
    mv "$SESSION_DIR.tmp" "$SESSION_DIR"
    exit 0
  fi
  if [ -n "$REC_URL" ]; then
    # The same address: the workdir is only compared, never repaired.
    if ! git -C "$SESSION_DIR" config --get kubeadp.appliedRef >/dev/null 2>&1; then
      # A clone from before the marker (2026.12.x): record the requested
      # ref and touch nothing; nobody changed anything.
      git -C "$SESSION_DIR" config kubeadp.appliedRef "$REPO_REF"
      exit 0
    fi
    REC_REF="$(git -C "$SESSION_DIR" config --get kubeadp.appliedRef)"
    if [ "$REC_REF" = "$REPO_REF" ]; then
      exit 0
    fi
    # A ref switch must not lose anything: the working tree, the commits
    # only HEAD holds, and (checked after the fetch, below) the local
    # branch the switch would reset.
    blocked=""
    if [ -n "$(git -C "$SESSION_DIR" status --porcelain)" ]; then
      blocked="uncommitted changes or untracked files"
    fi
    if [ -n "$(git -C "$SESSION_DIR" rev-list HEAD --not --remotes 2>/dev/null || true)" ]; then
      [ -n "$blocked" ] && blocked="$blocked, "
      blocked="${blocked}commits that no remote branch has"
    fi
    if [ -n "$blocked" ]; then
      write_note "ref-blocked $REPO_REF: $blocked | way out: commit or discard the changes, push or drop the commits, then reapply the repository (change spec.repo.ref to another value and back)"
      exit 0
    fi
    if ! git -C "$SESSION_DIR" fetch -q origin; then
      write_note "ref-blocked $REPO_REF: the repository could not be fetched | way out: fix the remote or the credentials, then reapply the repository"
      exit 0
    fi
    TARGET="$REPO_REF"
    if [ -z "$TARGET" ]; then
      TARGET="$(default_branch "$SESSION_DIR")"
      if [ -z "$TARGET" ]; then
        write_note "ref-blocked : the default branch of the remote is unknown | way out: set spec.repo.ref to an existing branch or tag, then reapply the repository"
        exit 0
      fi
    fi
    # The switch resets the local branch of the checked-out ref; block when
    # that branch has commits no remote branch has.
    if git -C "$SESSION_DIR" rev-parse -q --verify "refs/remotes/origin/$TARGET^{commit}" >/dev/null 2>&1; then
      if git -C "$SESSION_DIR" rev-parse -q --verify "refs/heads/$TARGET^{commit}" >/dev/null 2>&1; then
        if [ -n "$(git -C "$SESSION_DIR" rev-list "refs/heads/$TARGET" --not --remotes)" ]; then
          write_note "ref-blocked $REPO_REF: the local branch $TARGET has commits that no remote branch has | way out: push or drop the commits, then reapply the repository (change spec.repo.ref to another value and back)"
          exit 0
        fi
      fi
      git -C "$SESSION_DIR" checkout -q -B "$TARGET" "refs/remotes/origin/$TARGET"
    elif git -C "$SESSION_DIR" rev-parse -q --verify "refs/tags/$TARGET^{commit}" >/dev/null 2>&1; then
      git -c advice.detachedHead=false -C "$SESSION_DIR" checkout -q --detach "refs/tags/$TARGET"
    else
      write_note "ref-blocked $REPO_REF: the ref is not on the remote | way out: point spec.repo.ref at an existing branch or tag, then reapply the repository"
      exit 0
    fi
    git -C "$SESSION_DIR" config kubeadp.appliedRef "$REPO_REF"
    write_note "ref-applied $REPO_REF"
    exit 0
  fi
  # No recorded address: not a clone of the repository. The new clone is
  # made first, then the workdir is moved aside (kept).
  clone_tmp
  mv "$SESSION_DIR" "$SESSION_DIR.broken.$NOW"
  mv "$SESSION_DIR.tmp" "$SESSION_DIR"
  exit 0
fi

rm -f "$NOTE"
clone_tmp
move_new_in
exit 0
`

// sessionCloneNoteFile is the name of the note file the session-clone init
// container writes next to the session workdir when it changed the repository
// (the kept folder of a changed url, or the reason a ref change was not
// applied). The daemon reads it at every session start and never deletes it;
// a fresh clone of a new workdir removes it.
const sessionCloneNoteFile = "kubeadp-repo-note"

// buildSessionCloneInit builds the init container keeping a session
// repository in its workdir in step with the session spec. It clones the
// repository into the workdir, leaves a comparable workdir alone on every
// later start (recording the requested ref on a clone from before the
// marker), clones a changed address before the previous clone is moved
// aside (keeping it), and switches the checked out ref only when nothing
// would be lost. The work it did is recorded in the note file next to the
// workdir. Credentials reach git through a credential helper that reads env
// vars, never through .git/config or the URL, and the user part of an
// address never reaches the note.
func buildSessionCloneInit(s *kubeadpv1alpha1.AgentSession, image, workspaceDir string) corev1.Container {
	repo := s.Spec.Repo
	env := []corev1.EnvVar{
		{Name: "HOME", Value: DefaultHomeDir}, {Name: "GIT_TERMINAL_PROMPT", Value: "0"},
		{Name: "SESSION_DIR", Value: SessionWorkDir(workspaceDir, s)},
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
	script := sessionCloneScript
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

	// Init containers: stale locks first, session clones last (after repo-sync).
	// When sessions.apply is active, bare sessions are managed live via API and must not alter
	// the Deployment pod template (which would roll the orchestrator pod).
	liveApply := AgentHasFeature(agent, kubeadp.FeatureSessionsApply)
	var bare []string
	var clones []corev1.Container
	for _, s := range sortedSessions(sessions) {
		if s.Spec.Repo == nil {
			// A folder that is decided later would restart the pod.
			if !liveApply && !sessionWaitsForFolder(&s) {
				bare = append(bare, SessionWorkDir(ws, &s))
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
