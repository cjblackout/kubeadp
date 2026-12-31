// Copyright Contributors to the kubeadp project

package controller

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"path"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/kubeadp"
	"github.com/cjblackout/kubeadp/internal/logging"
)

const (
	// runCredsFeature is the daemon capability that accepts per-run credentials.
	runCredsFeature = "run.credentials"
	// runSettingsFeature is the daemon capability that applies per-run settings
	// (grants, skills, mcpServers, instructions).
	runSettingsFeature = "run.settings"

	runCredsReasonDelivered       = "Delivered"
	runCredsReasonUnsupported     = "Unsupported"
	runSettingsReasonUnsupported  = "SettingsUnsupported"
	runCredsReasonSecretNotFound  = "SecretNotFound"
	runCredsReasonKeyMissing      = "SecretKeyMissing"
	runCredsReasonInvalid         = "InvalidCredential"
	runCredsReasonDeliveryFailed  = "DeliveryFailed"
	runCredsReasonRevoked         = "Revoked"
	runCredsReasonMountUnsupp     = "MountPathUnsupported"
	runCredsReasonPayloadTooLarge = "PayloadTooLarge"
	runCredsReasonSettingsInvalid = "SettingsInvalid"

	runCredsHashAnnotation   = "kubeadp.io/credentials-hash"
	runCredsBootIDAnnotation = "kubeadp.io/credentials-boot-id"

	runCredsRetryBackoff = 15 * time.Second
	runCredsCallTimeout  = 10 * time.Second
	defaultCredFileMode  = int32(0o600)
)

var (
	envNamePattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

	deniedCredEnvExact = map[string]struct{}{
		"PATH": {}, "HOME": {}, "SHELL": {}, "USER": {}, "LOGNAME": {},
		"TMPDIR": {}, "TERM": {}, "IFS": {}, "ENV": {}, "BASH_ENV": {},
		"CDPATH": {}, "NODE_OPTIONS": {}, "NODE_PATH": {},
		"PYTHONPATH": {}, "PYTHONHOME": {}, "PYTHONSTARTUP": {},
		"RUBYOPT": {}, "PERL5OPT": {}, "KUBECONFIG": {},
		"HTTPS_PROXY": {}, "HTTP_PROXY": {}, "NO_PROXY": {},
		"https_proxy": {}, "http_proxy": {}, "no_proxy": {},
		// Engine sign-in and provider keys stay on Agent.spec.credentials.
		"ANTHROPIC_API_KEY": {}, "ANTHROPIC_AUTH_TOKEN": {},
		"CLAUDE_CODE_OAUTH_TOKEN": {}, "CLAUDE_CODE_USE_BEDROCK": {}, "CLAUDE_CODE_USE_VERTEX": {},
		"OPENAI_API_KEY": {}, "GOOGLE_API_KEY": {}, "GEMINI_API_KEY": {},
		"OPENROUTER_API_KEY": {}, "OPENCODE_API_KEY": {}, "ANTIGRAVITY_API_KEY": {},
	}

	deniedCredEnvPrefixes = []string{
		"LD_",
		"KUBEADP_",
		"AGENT_RUN_",
		"GIT_CONFIG_",
	}

	allowedCredMountRoots = []string{
		"/etc/ssl/certs",
		"/etc/kubeadp-run",
		"/run/secrets",
		"/home/agent/.ssh",
		"/home/agent/.config",
		"/home/agent/.docker",
		"/home/agent/.kube",
		"/home/agent/.aws",
		"/home/agent/.gnupg",
	}
)

// resolvedCredentialRef pairs a Credential spec with its origin.
type resolvedCredentialRef struct {
	cred   kubeadpv1alpha1.Credential
	origin kubeadpv1alpha1.RunCredentialOrigin
}

// secretVersionMeta carries only non-secret identity/version metadata of a
// resolved Secret so the change-detection hash never touches secret values.
type secretVersionMeta struct {
	Name            string `json:"name"`
	Env             string `json:"env,omitempty"`
	MountPath       string `json:"mount_path,omitempty"`
	FileMode        int32  `json:"file_mode,omitempty"`
	SecretName      string `json:"secret_name"`
	SecretKey       string `json:"secret_key,omitempty"`
	SecretUID       string `json:"secret_uid"`
	ResourceVersion string `json:"resource_version"`
}

// mergeRunCredentials combines Project and run (Session/Job) credentials.
// The run entry wins when both declare the same name.
func mergeRunCredentials(
	projectCreds []kubeadpv1alpha1.Credential,
	runCreds []kubeadpv1alpha1.Credential,
	runOrigin kubeadpv1alpha1.RunCredentialOrigin,
) []resolvedCredentialRef {
	if len(projectCreds) == 0 && len(runCreds) == 0 {
		return nil
	}
	byName := make(map[string]int, len(projectCreds)+len(runCreds))
	out := make([]resolvedCredentialRef, 0, len(projectCreds)+len(runCreds))
	add := func(list []kubeadpv1alpha1.Credential, origin kubeadpv1alpha1.RunCredentialOrigin) {
		for _, c := range list {
			ref := resolvedCredentialRef{cred: c, origin: origin}
			if idx, ok := byName[c.Name]; ok {
				out[idx] = ref
				continue
			}
			byName[c.Name] = len(out)
			out = append(out, ref)
		}
	}
	add(projectCreds, kubeadpv1alpha1.RunCredentialOriginProject)
	add(runCreds, runOrigin)
	return out
}

func validateRunCredentialName(name string) error {
	if name == "" || name == "." || name == ".." || strings.ContainsAny(name, `/\`) || strings.ContainsRune(name, 0) {
		return fmt.Errorf("invalid credential name %q", name)
	}
	return nil
}

func validateRunCredentialEnv(name string) error {
	if !envNamePattern.MatchString(name) {
		return fmt.Errorf("env name %q is not a valid environment variable name", name)
	}
	if _, denied := deniedCredEnvExact[name]; denied {
		return fmt.Errorf("env name %q is reserved and cannot be set by a run credential", name)
	}
	for _, prefix := range deniedCredEnvPrefixes {
		if strings.HasPrefix(name, prefix) {
			return fmt.Errorf("env name %q uses reserved prefix %q", name, prefix)
		}
	}
	return nil
}

func validateRunCredentialMountPath(raw string) error {
	if raw == "" || strings.ContainsRune(raw, 0) || !strings.HasPrefix(raw, "/") {
		return fmt.Errorf("mountPath %q must be an absolute path", raw)
	}
	for _, seg := range strings.Split(raw, "/") {
		if seg == ".." {
			return fmt.Errorf("mountPath %q must not contain '..'", raw)
		}
	}
	cleaned := path.Clean(raw)
	for _, root := range allowedCredMountRoots {
		if strings.HasPrefix(cleaned, root+"/") {
			return nil
		}
	}
	return fmt.Errorf("mountPath %q is outside the allowed credential roots", raw)
}

func validateEnvValue(raw []byte, credName, secretName, key string) error {
	if !utf8.Valid(raw) {
		return fmt.Errorf("credential %q: key %q in Secret %q is not valid UTF-8 and cannot be exposed as an env var", credName, key, secretName)
	}
	if bytes.IndexByte(raw, 0) >= 0 {
		return fmt.Errorf("credential %q: key %q in Secret %q contains a NUL byte and cannot be exposed as an env var", credName, key, secretName)
	}
	return nil
}

func effectiveCredFileMode(mode *int32) int32 {
	if mode == nil {
		return defaultCredFileMode
	}
	m := *mode & 0o700
	if m == 0 {
		return defaultCredFileMode
	}
	return m
}

func strVal(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func hasMountPathCreds(refs []resolvedCredentialRef) bool {
	for _, r := range refs {
		if r.cred.MountPath != nil && *r.cred.MountPath != "" {
			return true
		}
	}
	return false
}

// resolveRunCredentials reads referenced Secrets and builds the base64 delivery
// payload, status entries, and metadata-only SHA-256 fingerprint (built from
// Secret UID, resourceVersion, and reference metadata — never secret values).
func resolveRunCredentials(
	ctx context.Context,
	c client.Reader,
	namespace string,
	refs []resolvedCredentialRef,
) (kubeadp.RunCredsPayload, []kubeadpv1alpha1.RunCredentialStatus, string, string, error) {
	if len(refs) == 0 {
		return kubeadp.RunCredsPayload{}, nil, "", "", nil
	}

	statuses := make([]kubeadpv1alpha1.RunCredentialStatus, 0, len(refs))
	items := make([]kubeadp.RunCredEntry, 0, len(refs))
	metaList := make([]secretVersionMeta, 0, len(refs))
	seenEnv := make(map[string]string)
	seenMount := make(map[string]string)
	var firstReason string
	var firstErr error

	fail := func(st kubeadpv1alpha1.RunCredentialStatus, reason, msg string) {
		st.Message = msg
		statuses = append(statuses, st)
		if firstErr == nil {
			firstReason = reason
			firstErr = errors.New(msg)
		}
	}

	for _, ref := range refs {
		cred := ref.cred
		st := kubeadpv1alpha1.RunCredentialStatus{
			Name:       cred.Name,
			Origin:     ref.origin,
			SecretName: cred.SecretRef.Name,
			Key:        strVal(cred.SecretRef.Key),
			Env:        strVal(cred.Env),
			MountPath:  strVal(cred.MountPath),
			State:      kubeadpv1alpha1.RunCredentialStatePending,
		}
		if err := validateRunCredentialName(cred.Name); err != nil {
			st.State = kubeadpv1alpha1.RunCredentialStateInvalid
			fail(st, runCredsReasonInvalid, err.Error())
			continue
		}
		if cred.SecretRef.Name == "" {
			st.State = kubeadpv1alpha1.RunCredentialStateInvalid
			fail(st, runCredsReasonInvalid, fmt.Sprintf("credential %q has no secretRef.name", cred.Name))
			continue
		}
		if cred.Env != nil && *cred.Env != "" {
			if cred.SecretRef.Key == nil || *cred.SecretRef.Key == "" {
				st.State = kubeadpv1alpha1.RunCredentialStateInvalid
				fail(st, runCredsReasonInvalid, fmt.Sprintf("credential %q sets env without secretRef.key", cred.Name))
				continue
			}
			if err := validateRunCredentialEnv(*cred.Env); err != nil {
				st.State = kubeadpv1alpha1.RunCredentialStateInvalid
				fail(st, runCredsReasonInvalid, fmt.Sprintf("credential %q: %s", cred.Name, err.Error()))
				continue
			}
			if prev, dup := seenEnv[*cred.Env]; dup {
				st.State = kubeadpv1alpha1.RunCredentialStateInvalid
				fail(st, runCredsReasonInvalid, fmt.Sprintf("credential %q duplicates env %q already used by %q", cred.Name, *cred.Env, prev))
				continue
			}
			seenEnv[*cred.Env] = cred.Name
		}
		if cred.MountPath != nil && *cred.MountPath != "" {
			if err := validateRunCredentialMountPath(*cred.MountPath); err != nil {
				st.State = kubeadpv1alpha1.RunCredentialStateInvalid
				fail(st, runCredsReasonInvalid, fmt.Sprintf("credential %q: %s", cred.Name, err.Error()))
				continue
			}
			cleaned := path.Clean(*cred.MountPath)
			if prev, dup := seenMount[cleaned]; dup {
				st.State = kubeadpv1alpha1.RunCredentialStateInvalid
				fail(st, runCredsReasonInvalid, fmt.Sprintf("credential %q duplicates mountPath %q already used by %q", cred.Name, cleaned, prev))
				continue
			}
			seenMount[cleaned] = cred.Name
		}

		var secret corev1.Secret
		if err := c.Get(ctx, types.NamespacedName{Namespace: namespace, Name: cred.SecretRef.Name}, &secret); err != nil {
			if apierrors.IsNotFound(err) {
				st.State = kubeadpv1alpha1.RunCredentialStateMissing
				fail(st, runCredsReasonSecretNotFound, fmt.Sprintf("credential %q: Secret %q not found", cred.Name, cred.SecretRef.Name))
				continue
			}
			st.State = kubeadpv1alpha1.RunCredentialStateMissing
			fail(st, runCredsReasonSecretNotFound, fmt.Sprintf("credential %q: cannot read Secret %q", cred.Name, cred.SecretRef.Name))
			continue
		}

		entry := kubeadp.RunCredEntry{
			Name:      cred.Name,
			Env:       strVal(cred.Env),
			MountPath: strVal(cred.MountPath),
			FileMode:  effectiveCredFileMode(cred.FileMode),
		}

		if cred.SecretRef.Key != nil && *cred.SecretRef.Key != "" {
			key := *cred.SecretRef.Key
			raw, ok := secret.Data[key]
			if !ok {
				st.State = kubeadpv1alpha1.RunCredentialStateMissing
				fail(st, runCredsReasonKeyMissing, fmt.Sprintf("credential %q: key %q not found in Secret %q", cred.Name, key, cred.SecretRef.Name))
				continue
			}
			if cred.Env != nil && *cred.Env != "" {
				if err := validateEnvValue(raw, cred.Name, cred.SecretRef.Name, key); err != nil {
					st.State = kubeadpv1alpha1.RunCredentialStateInvalid
					fail(st, runCredsReasonInvalid, err.Error())
					continue
				}
			}
			encoded := base64.StdEncoding.EncodeToString(raw)
			entry.ValueB64 = &encoded
		} else {
			filesB64 := make(map[string]string, len(secret.Data))
			bad := false
			for k, v := range secret.Data {
				if cred.MountPath == nil || *cred.MountPath == "" {
					if err := validateRunCredentialEnv(k); err != nil {
						st.State = kubeadpv1alpha1.RunCredentialStateInvalid
						fail(st, runCredsReasonInvalid, fmt.Sprintf("credential %q key %q: %s", cred.Name, k, err.Error()))
						bad = true
						break
					}
					if prev, dup := seenEnv[k]; dup {
						st.State = kubeadpv1alpha1.RunCredentialStateInvalid
						fail(st, runCredsReasonInvalid, fmt.Sprintf("credential %q duplicates env %q already used by %q", cred.Name, k, prev))
						bad = true
						break
					}
					if err := validateEnvValue(v, cred.Name, cred.SecretRef.Name, k); err != nil {
						st.State = kubeadpv1alpha1.RunCredentialStateInvalid
						fail(st, runCredsReasonInvalid, err.Error())
						bad = true
						break
					}
					seenEnv[k] = cred.Name
				} else if err := validateRunCredentialName(k); err != nil {
					st.State = kubeadpv1alpha1.RunCredentialStateInvalid
					fail(st, runCredsReasonInvalid, fmt.Sprintf("credential %q key %q is not a valid filename", cred.Name, k))
					bad = true
					break
				}
				filesB64[k] = base64.StdEncoding.EncodeToString(v)
			}
			if bad {
				continue
			}
			entry.FilesB64 = filesB64
		}

		st.State = kubeadpv1alpha1.RunCredentialStateDelivered
		statuses = append(statuses, st)
		items = append(items, entry)
		metaList = append(metaList, secretVersionMeta{
			Name:            cred.Name,
			Env:             entry.Env,
			MountPath:       entry.MountPath,
			FileMode:        entry.FileMode,
			SecretName:      cred.SecretRef.Name,
			SecretKey:       strVal(cred.SecretRef.Key),
			SecretUID:       string(secret.UID),
			ResourceVersion: secret.ResourceVersion,
		})
	}

	if firstErr != nil {
		return kubeadp.RunCredsPayload{}, statuses, "", firstReason, firstErr
	}
	payload := kubeadp.RunCredsPayload{Items: items}
	return payload, statuses, runCredsMetaFingerprint(metaList), "", nil
}

// runCredsMetaFingerprint hashes only Secret UID, resourceVersion, and
// credential reference metadata. Secret values never enter this hash.
func runCredsMetaFingerprint(list []secretVersionMeta) string {
	cp := make([]secretVersionMeta, len(list))
	copy(cp, list)
	sort.Slice(cp, func(i, j int) bool { return cp[i].Name < cp[j].Name })
	b, _ := json.Marshal(cp)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func loadProjectCredentials(ctx context.Context, c client.Reader, namespace, projectName string) ([]kubeadpv1alpha1.Credential, error) {
	if projectName == "" {
		return nil, nil
	}
	var p kubeadpv1alpha1.Project
	if err := c.Get(ctx, types.NamespacedName{Namespace: namespace, Name: projectName}, &p); err != nil {
		return nil, err
	}
	return p.Spec.Credentials, nil
}

type runCredsRun struct {
	// contextText returns the contexts without a path, which a session gets
	// with its instructions; nil for a job, whose prompt holds them.
	contextText     func(ctx context.Context) (string, error)
	obj             client.Object
	agentName       string
	project         string
	specCreds       []kubeadpv1alpha1.Credential
	specGrants      *kubeadpv1alpha1.SessionGrants
	specContexts    []kubeadpv1alpha1.ContextItem
	specSkills      []kubeadpv1alpha1.SkillSource
	specMCPServers  []kubeadpv1alpha1.MCPServerSpec
	specInstr       *corev1.ConfigMapKeySelector
	sandbox         *bool
	origin          kubeadpv1alpha1.RunCredentialOrigin
	settingOrigin   kubeadpv1alpha1.RunSettingOrigin
	status          *[]kubeadpv1alpha1.RunCredentialStatus
	effectiveStatus **kubeadpv1alpha1.RunEffectiveSettings
	conditions      *[]metav1.Condition
	put             func(context.Context, *kubeadp.Client, kubeadp.RunCredsPayload) error
	remove          func(context.Context, *kubeadp.Client) error
}

func jobRunCredsRun(job *kubeadpv1alpha1.Job) runCredsRun {
	return runCredsRun{
		obj:             job,
		agentName:       jobAgentName(job),
		project:         job.Spec.Project,
		specCreds:       job.Spec.Credentials,
		specGrants:      job.Spec.Grants,
		specContexts:    job.Spec.Contexts,
		specSkills:      job.Spec.Skills,
		specMCPServers:  job.Spec.MCPServers,
		specInstr:       job.Spec.Instructions,
		sandbox:         job.Spec.Sandbox,
		origin:          kubeadpv1alpha1.RunCredentialOriginJob,
		settingOrigin:   kubeadpv1alpha1.RunSettingOriginJob,
		status:          &job.Status.Credentials,
		effectiveStatus: &job.Status.Effective,
		conditions:      &job.Status.Conditions,
		put: func(ctx context.Context, w *kubeadp.Client, p kubeadp.RunCredsPayload) error {
			return w.PutJobRunCreds(ctx, job.Status.JobID, p)
		},
		remove: func(ctx context.Context, w *kubeadp.Client) error {
			if job.Status.JobID == "" {
				return nil
			}
			return w.DeleteJobRunCreds(ctx, job.Status.JobID)
		},
	}
}

func sessionRunCredsRun(session *kubeadpv1alpha1.AgentSession) runCredsRun {
	return runCredsRun{
		obj:             session,
		agentName:       session.Spec.AgentRef.Name,
		project:         session.Spec.Project,
		specCreds:       session.Spec.Credentials,
		specGrants:      session.Spec.Grants,
		specContexts:    session.Spec.Contexts,
		specSkills:      session.Spec.Skills,
		specMCPServers:  session.Spec.MCPServers,
		specInstr:       session.Spec.Instructions,
		sandbox:         session.Spec.Sandbox,
		origin:          kubeadpv1alpha1.RunCredentialOriginSession,
		settingOrigin:   kubeadpv1alpha1.RunSettingOriginSession,
		status:          &session.Status.Credentials,
		effectiveStatus: &session.Status.Effective,
		conditions:      &session.Status.Conditions,
		put: func(ctx context.Context, w *kubeadp.Client, p kubeadp.RunCredsPayload) error {
			return w.PutSessionRunCreds(ctx, session.Name, p)
		},
		remove: func(ctx context.Context, w *kubeadp.Client) error {
			return w.DeleteSessionRunCreds(ctx, session.Name)
		},
	}
}

func (run runCredsRun) setCondition(status metav1.ConditionStatus, reason, message string) {
	setStatusConditionSanitized(run.conditions, metav1.Condition{
		Type:               kubeadpv1alpha1.RunCredentialsCondition,
		Status:             status,
		Reason:             reason,
		Message:            message,
		ObservedGeneration: run.obj.GetGeneration(),
	})
}

func (run runCredsRun) delivered() bool {
	return run.obj.GetAnnotations()[runCredsHashAnnotation] != "" ||
		meta.IsStatusConditionTrue(*run.conditions, kubeadpv1alpha1.RunCredentialsCondition)
}

func (run runCredsRun) record(ctx context.Context, c client.Client, hash, bootID string) error {
	annotations := maps.Clone(run.obj.GetAnnotations())
	if annotations == nil {
		annotations = map[string]string{}
	}
	delete(annotations, runCredsHashAnnotation)
	delete(annotations, runCredsBootIDAnnotation)
	if hash != "" {
		annotations[runCredsHashAnnotation] = hash
		if bootID != "" {
			annotations[runCredsBootIDAnnotation] = bootID
		}
	}
	if maps.Equal(annotations, run.obj.GetAnnotations()) {
		return nil
	}
	updated := run.obj.DeepCopyObject().(client.Object)
	updated.SetAnnotations(annotations)
	patch := client.MergeFromWithOptions(run.obj, client.MergeFromWithOptimisticLock{})
	if err := c.Patch(ctx, updated, patch); err != nil {
		return err
	}
	run.obj.SetAnnotations(updated.GetAnnotations())
	run.obj.SetResourceVersion(updated.GetResourceVersion())
	return nil
}

// clearRunCreds removes delivered credentials from the daemon.
// When keepOnFailure is true (used when revoking credentials on a still-running
// run), annotations are kept if the daemon could not be reached so the next
// reconcile retries the removal.
func clearRunCreds(ctx context.Context, c client.Client, run runCredsRun) {
	_ = clearRunCredsKeepOnFailure(ctx, c, run, false)
}

func clearRunCredsKeepOnFailure(ctx context.Context, c client.Client, run runCredsRun, keepOnFailure bool) bool {
	if !run.delivered() {
		return true
	}
	logger := log.FromContext(ctx)
	removed := true
	if run.agentName != "" {
		agent := &kubeadpv1alpha1.Agent{}
		err := c.Get(ctx, types.NamespacedName{Name: run.agentName, Namespace: run.obj.GetNamespace()}, agent)
		if err != nil {
			if !apierrors.IsNotFound(err) {
				removed = false
			}
		} else if meta.IsStatusConditionFalse(agent.Status.Conditions, kubeadpv1alpha1.ConditionTypeWorkerReachable) {
			removed = false
			err = errors.New("agent worker is unreachable")
		} else {
			var worker *kubeadp.Client
			if worker, err = buildWorkerClientForAgent(ctx, c, agent); err == nil {
				callCtx, cancel := context.WithTimeout(ctx, runCredsCallTimeout)
				err = run.remove(callCtx, worker)
				cancel()
			}
			if err != nil && !apierrors.IsNotFound(err) && !kubeadp.IsNotFound(err) {
				removed = false
			}
		}
		if !removed {
			logging.Fail(logger, logging.LevelWarn, "run-creds-remove:"+run.obj.GetNamespace()+"/"+run.obj.GetName(),
				"remove per-run credentials from the agent", err,
				logging.Object(string(run.origin), run.obj.GetNamespace(), run.obj.GetName()),
				logging.Action("retry"),
				logging.Hint("the annotations are kept so removal is retried when the agent is reachable"))
			if keepOnFailure {
				return false
			}
		}
	}
	if err := run.record(ctx, c, "", ""); err != nil && !apierrors.IsNotFound(err) && !isHarmlessWriteError(err) {
		logging.Fail(logger, logging.LevelWarn, "run-creds-record-clear:"+run.obj.GetNamespace()+"/"+run.obj.GetName(),
			"clear per-run credential annotations", err,
			logging.Object(string(run.origin), run.obj.GetNamespace(), run.obj.GetName()),
			logging.Action("retry"))
	}
	return removed
}

// runPayloadResult is returned by buildRunPayload, the single builder used by
// job start, job retry, reconcileRunCreds (restart re-delivery), and session apply.
type runPayloadResult struct {
	Payload         *kubeadp.RunCredsPayload
	Statuses        []kubeadpv1alpha1.RunCredentialStatus
	Hash            string // SHA-256 over credential metadata AND all run settings
	EffectiveStatus *kubeadpv1alpha1.RunEffectiveSettings
	Reason          string
	Err             error
}

// runPayloadHash combines the non-secret credential metadata fingerprint with a
// canonical JSON hash of the non-secret run settings so changing any grant,
// ConfigMap, skill, MCP server, or instruction triggers re-delivery.
func runPayloadHash(credsHash string, payload *kubeadp.RunCredsPayload) string {
	h := sha256.New()
	h.Write([]byte(credsHash))
	h.Write([]byte{0})
	if payload != nil {
		settingsOnly := struct {
			Grants       *kubeadp.RunGrantsPayload     `json:"grants,omitempty"`
			Skills       []kubeadp.RunSkillEntry       `json:"skills,omitempty"`
			MCPServers   []kubeadp.RunMCPServerEntry   `json:"mcp_servers,omitempty"`
			Instructions []kubeadp.RunInstructionEntry `json:"instructions,omitempty"`
		}{
			Grants:       payload.Grants,
			Skills:       payload.Skills,
			MCPServers:   payload.MCPServers,
			Instructions: payload.Instructions,
		}
		b, _ := json.Marshal(settingsOnly)
		h.Write(b)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// buildRunPayload is the single function that resolves credentials and run
// settings into one RunCredsPayload and computes the full-payload hash.
func buildRunPayload(
	ctx context.Context,
	c client.Reader,
	run runCredsRun,
	agent *kubeadpv1alpha1.Agent,
	allowEmptyClear bool,
) runPayloadResult {
	var res runPayloadResult
	var proj *kubeadpv1alpha1.Project
	if run.project != "" {
		var p kubeadpv1alpha1.Project
		if err := c.Get(ctx, types.NamespacedName{Namespace: run.obj.GetNamespace(), Name: run.project}, &p); err != nil {
			res.Reason = "ProjectReadError"
			if apierrors.IsNotFound(err) {
				res.Reason = "ProjectNotFound"
			}
			res.Err = fmt.Errorf("cannot read Project %q: %w", run.project, err)
			return res
		}
		proj = &p
	}

	var projCreds []kubeadpv1alpha1.Credential
	var projGrants *kubeadpv1alpha1.SessionGrants
	var projContexts []kubeadpv1alpha1.ContextItem
	var projSkills []kubeadpv1alpha1.SkillSource
	var projMCP []kubeadpv1alpha1.MCPServerSpec
	var projInstr *corev1.ConfigMapKeySelector
	if proj != nil {
		projCreds = proj.Spec.Credentials
		projGrants = proj.Spec.Grants
		projContexts = projectContexts(proj)
		projSkills = projectSkills(proj)
		projMCP = proj.Spec.MCPServers
		projInstr = proj.Spec.Instructions
	}

	refs := mergeRunCredentials(projCreds, run.specCreds, run.origin)
	resolved := resolveRunSettings(RunSettingsInput{
		RunOrigin:           run.settingOrigin,
		ProjectGrants:       projGrants,
		RunGrants:           run.specGrants,
		ProjectCredentials:  projCreds,
		RunCredentials:      run.specCreds,
		ProjectContexts:     projContexts,
		RunContexts:         run.specContexts,
		ProjectSkills:       projSkills,
		RunSkills:           run.specSkills,
		ProjectMCPServers:   projMCP,
		RunMCPServers:       run.specMCPServers,
		ProjectInstructions: projInstr,
		RunInstructions:     run.specInstr,
	})
	res.EffectiveStatus = resolved.Status

	payload := kubeadp.RunCredsPayload{Items: []kubeadp.RunCredEntry{}}
	credsHash := ""
	if len(refs) > 0 {
		if agent == nil || agent.Status.Worker == nil || !AgentHasFeature(agent, runCredsFeature) {
			res.Reason = runCredsReasonUnsupported
			res.Err = errors.New("the agent does not support per-run credentials yet; update its image")
			return res
		}
		if run.sandbox != nil && !*run.sandbox && hasMountPathCreds(refs) {
			res.Reason = runCredsReasonMountUnsupp
			res.Err = errors.New("this sandbox mode does not support mountPath credentials")
			return res
		}
		var resolveErr error
		payload, res.Statuses, credsHash, res.Reason, resolveErr = resolveRunCredentials(ctx, c, run.obj.GetNamespace(), refs)
		if resolveErr != nil {
			res.Err = resolveErr
			return res
		}
	}

	if reason, err := populateRunSettingsPayload(ctx, c, run.obj.GetNamespace(), resolved, &payload); err != nil {
		res.Reason = reason
		res.Err = err
		return res
	}
	if run.contextText != nil {
		text, err := run.contextText(ctx)
		if err != nil {
			res.Reason, res.Err = runCredsReasonSettingsInvalid, err
			return res
		}
		if text != "" {
			payload.Instructions = append(payload.Instructions, kubeadp.RunInstructionEntry{Origin: string(run.settingOrigin), Content: text})
		}
	}

	// Refuse starting on an older agent that does not advertise run.settings
	// when grants, skills, mcpServers, or instructions are present, so they are
	// never silently ignored.
	hasRunSettings := payload.Grants != nil ||
		len(payload.Skills) > 0 ||
		len(payload.MCPServers) > 0 ||
		len(payload.Instructions) > 0
	if hasRunSettings && (agent == nil || agent.Status.Worker == nil || !AgentHasFeature(agent, runSettingsFeature)) {
		res.Reason = runSettingsReasonUnsupported
		res.Err = errors.New("the agent does not support per-run settings (grants, skills, mcpServers, instructions) yet; update its image")
		return res
	}

	if payload.IsEmpty() {
		if allowEmptyClear && (run.delivered() || (run.status != nil && len(*run.status) > 0)) {
			empty := kubeadp.RunCredsPayload{Items: []kubeadp.RunCredEntry{}}
			res.Payload = &empty
		}
		return res
	}
	res.Payload = &payload
	res.Hash = runPayloadHash(credsHash, &payload)
	return res
}

func reconcileRunCreds(
	ctx context.Context,
	c client.Client,
	run runCredsRun,
	agent *kubeadpv1alpha1.Agent,
	worker *kubeadp.Client,
	saveStatus func() error,
) error {
	if agent == nil || agent.Status.Worker == nil {
		return nil
	}
	res := buildRunPayload(ctx, c, run, agent, false)
	if run.status != nil {
		*run.status = res.Statuses
	}
	if res.Err != nil {
		if res.Reason == "ProjectNotFound" || res.Reason == "ProjectReadError" {
			run.setCondition(metav1.ConditionFalse, res.Reason, res.Err.Error())
			_ = saveStatus()
			return res.Err
		}
		run.setCondition(metav1.ConditionFalse, res.Reason, res.Err.Error())
		return saveStatus()
	}
	if res.Payload == nil {
		if !run.delivered() {
			return nil
		}
		if !clearRunCredsKeepOnFailure(ctx, c, run, true) {
			return nil
		}
		*run.status = nil
		run.setCondition(metav1.ConditionFalse, runCredsReasonRevoked, "All per-run credentials were removed")
		return saveStatus()
	}
	if worker == nil || meta.IsStatusConditionFalse(agent.Status.Conditions, kubeadpv1alpha1.ConditionTypeWorkerReachable) {
		return nil
	}

	bootID := agentBootID(agent)
	ann := run.obj.GetAnnotations()
	if ann[runCredsHashAnnotation] == res.Hash && (bootID == "" || ann[runCredsBootIDAnnotation] == bootID) {
		// The delivery is recorded; a condition lost in a refused status write
		// comes back.
		if meta.IsStatusConditionTrue(*run.conditions, kubeadpv1alpha1.RunCredentialsCondition) {
			return nil
		}
		run.setCondition(metav1.ConditionTrue, runCredsReasonDelivered, "Per-run credentials were delivered")
		return saveStatus()
	}

	callCtx, cancel := context.WithTimeout(ctx, runCredsCallTimeout)
	defer cancel()
	if err := run.put(callCtx, worker, *res.Payload); err != nil {
		run.setCondition(metav1.ConditionFalse, runCredsReasonDeliveryFailed,
			"Delivering per-run credentials to the agent failed; retrying")
		return saveStatus()
	}
	if run.effectiveStatus != nil && res.EffectiveStatus != nil {
		*run.effectiveStatus = res.EffectiveStatus
	}
	run.setCondition(metav1.ConditionTrue, runCredsReasonDelivered, "Per-run credentials were delivered")
	if err := saveStatus(); err != nil {
		return err
	}
	if err := run.record(ctx, c, res.Hash, bootID); err != nil && !apierrors.IsNotFound(err) && !apierrors.IsConflict(err) {
		return err
	}
	return nil
}

// resolveJobStartCreds resolves per-run credentials and settings before a Job starts.
func (r *JobReconciler) resolveJobStartCreds(
	ctx context.Context,
	job *kubeadpv1alpha1.Job,
	agent *kubeadpv1alpha1.Agent,
) (*kubeadp.RunCredsPayload, string, *kubeadpv1alpha1.RunEffectiveSettings, error) {
	run := jobRunCredsRun(job)
	res := buildRunPayload(ctx, r.Client, run, agent, false)
	job.Status.Credentials = res.Statuses
	if res.Err != nil {
		run.setCondition(metav1.ConditionFalse, res.Reason, res.Err.Error())
		return nil, "", nil, res.Err
	}
	return res.Payload, res.Hash, res.EffectiveStatus, nil
}

// resolveJobRetryCreds resolves per-run credentials AND run settings to embed
// directly inside RetryRequest.credentials so retry never wipes settings.json.
func (r *JobReconciler) resolveJobRetryCreds(
	ctx context.Context,
	job *kubeadpv1alpha1.Job,
	agent *kubeadpv1alpha1.Agent,
) (*kubeadp.RunCredsPayload, string, error) {
	run := jobRunCredsRun(job)
	res := buildRunPayload(ctx, r.Client, run, agent, true)
	job.Status.Credentials = res.Statuses
	if res.Err != nil {
		run.setCondition(metav1.ConditionFalse, res.Reason, res.Err.Error())
		return nil, "", res.Err
	}
	return res.Payload, res.Hash, nil
}

// populateRunSettingsPayload resolves non-context run settings (grants,
// skills, mcpServers, instructions) into the unified RunCredsPayload and
// enforces MaxRunCredsPayloadBytes. Contexts (including URL contexts) go through
// the existing JobContexts path (`internal/controller/job_contexts.go`).
func populateRunSettingsPayload(
	ctx context.Context,
	c client.Reader,
	namespace string,
	resolved ResolvedRunSettings,
	payload *kubeadp.RunCredsPayload,
) (string, error) {
	if resolved.Grants != nil {
		payload.Grants = &kubeadp.RunGrantsPayload{
			ROPaths: append([]string(nil), resolved.Grants.ROPaths...),
			RWPaths: append([]string(nil), resolved.Grants.RWPaths...),
			Env:     append([]string(nil), resolved.Grants.Env...),
		}
	}

	// Skills: reuse processSkills so git metadata matches Agent skills exactly.
	// Validate skill names and entries in `names` cannot leave their directory.
	if len(resolved.Skills) > 0 {
		skillGMs, _ := processSkills(resolved.Skills)
		for i, gm := range skillGMs {
			skillName := resolved.Skills[i].Name
			if err := validateRunCredentialName(skillName); err != nil {
				return runCredsReasonSettingsInvalid, fmt.Errorf("skill name %q: %w", skillName, err)
			}
			for _, n := range gm.names {
				if err := validateRunCredentialName(n); err != nil {
					return runCredsReasonSettingsInvalid, fmt.Errorf("skill %q entry %q: %w", skillName, n, err)
				}
			}
			payload.Skills = append(payload.Skills, kubeadp.RunSkillEntry{
				Name: skillName,
				Git: &kubeadp.RunGitSource{
					Repository:        gm.repository,
					Ref:               gm.ref,
					Path:              gm.repoPath,
					Depth:             int32(gm.depth),
					RecurseSubmodules: gm.recurseSubmodules,
					Names:             append([]string(nil), gm.names...),
				},
			})
		}
	}

	// MCP servers: reuse extractNpmPackageName.
	for _, m := range resolved.MCPServers {
		payload.MCPServers = append(payload.MCPServers, kubeadp.RunMCPServerEntry{
			Name:    m.Name,
			Package: extractNpmPackageName(m.Package),
			Args:    append([]string(nil), m.Args...),
			Env:     maps.Clone(m.Env),
		})
	}

	// Instructions: read each ConfigMapKeySelector in resolved join order.
	for i, sel := range resolved.Instructions {
		if sel == nil || sel.Name == "" || sel.Key == "" {
			continue
		}
		content, err := getConfigMapKeyFromReader(c, ctx, namespace, sel.Name, sel.Key, sel.Optional)
		if err != nil {
			return runCredsReasonSettingsInvalid, fmt.Errorf("instructions[%d]: %w", i, err)
		}
		if content == "" {
			continue
		}
		origin := ""
		if resolved.Status != nil && i < len(resolved.Status.InstructionsOrigins) {
			origin = string(resolved.Status.InstructionsOrigins[i])
		}
		payload.Instructions = append(payload.Instructions, kubeadp.RunInstructionEntry{
			Origin:  origin,
			Content: content,
		})
	}

	// Enforce payload size limit with a clear condition.
	encoded, err := json.Marshal(payload)
	if err != nil {
		return runCredsReasonSettingsInvalid, fmt.Errorf("encode run payload: %w", err)
	}
	if len(encoded) > kubeadp.MaxRunCredsPayloadBytes {
		return runCredsReasonPayloadTooLarge, fmt.Errorf("run payload size %d bytes exceeds limit of %d bytes", len(encoded), kubeadp.MaxRunCredsPayloadBytes)
	}
	return "", nil
}
