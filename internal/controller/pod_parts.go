// Copyright Contributors to the kubeadp project

package controller

import (
	"crypto/sha256"
	"fmt"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/intstr"

	"maps"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/a2a"
)

// podPart is what one feature adds to the pod of an agent. Each builder
// returns one part; BuildServerDeployment and buildPod fold them together in
// a fixed order, so the rendered pod stays byte-identical to the old inline
// construction.
type podPart struct {
	volumes     []corev1.Volume
	mounts      []corev1.VolumeMount // of the server container
	env         []corev1.EnvVar      // of the server container
	envFrom     []corev1.EnvFromSource
	init        []corev1.Container
	sidecars    []corev1.Container
	annotations map[string]string
	every       podEvery // mounts and env for every container
	cmd         string   // shell prefix to prepend to the server command
}

// podEvery carries mounts and env that every pod container (init and server)
// receives, not only the server container.
type podEvery struct {
	mounts []corev1.VolumeMount
	env    []corev1.EnvVar
}

// add folds the given parts in order. Volumes, mounts, env, envFrom, init and
// sidecars keep the call order; annotations merge, user-supplied values win.
func (p *podPart) add(parts ...podPart) {
	for _, part := range parts {
		p.volumes = append(p.volumes, part.volumes...)
		p.mounts = append(p.mounts, part.mounts...)
		p.env = append(p.env, part.env...)
		p.envFrom = append(p.envFrom, part.envFrom...)
		p.init = append(p.init, part.init...)
		p.sidecars = append(p.sidecars, part.sidecars...)
		if len(part.annotations) > 0 {
			if p.annotations == nil {
				p.annotations = map[string]string{}
			}
			maps.Copy(p.annotations, part.annotations)
		}
		p.every.mounts = append(p.every.mounts, part.every.mounts...)
		p.every.env = append(p.every.env, part.every.env...)
		p.cmd += part.cmd
	}
}

// forEveryContainer pushes the every mounts and env onto each init container
// and the server container, in the order they were collected.
func (p *podPart) forEveryContainer() {
	for i := range p.init {
		p.init[i].VolumeMounts = append(p.init[i].VolumeMounts, p.every.mounts...)
		p.init[i].Env = append(p.init[i].Env, p.every.env...)
	}
	p.mounts = append(p.mounts, p.every.mounts...)
	p.env = append(p.env, p.every.env...)
}

// env builds a literal-name/value env list from alternating pairs.
func env(pairs ...string) []corev1.EnvVar {
	envs := make([]corev1.EnvVar, 0, len(pairs)/2)
	for i := 0; i+1 < len(pairs); i += 2 {
		envs = append(envs, corev1.EnvVar{Name: pairs[i], Value: pairs[i+1]})
	}
	return envs
}

func configMapVolume(name, cm string, optional *bool) corev1.Volume {
	return corev1.Volume{Name: name, VolumeSource: corev1.VolumeSource{ConfigMap: &corev1.ConfigMapVolumeSource{LocalObjectReference: corev1.LocalObjectReference{Name: cm}, Optional: optional}}}
}

func secretVolume(name, secret string) corev1.Volume {
	return corev1.Volume{Name: name, VolumeSource: corev1.VolumeSource{Secret: &corev1.SecretVolumeSource{SecretName: secret}}}
}

func emptyDirVolume(name string) corev1.Volume {
	return corev1.Volume{Name: name, VolumeSource: corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{}}}
}

func memoryVolume(name string) corev1.Volume {
	return corev1.Volume{Name: name, VolumeSource: corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{Medium: corev1.StorageMediumMemory}}}
}

func claimVolume(name, claim string) corev1.Volume {
	return corev1.Volume{Name: name, VolumeSource: corev1.VolumeSource{PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: claim}}}
}

func readOnly(name, path string) corev1.VolumeMount {
	return corev1.VolumeMount{Name: name, MountPath: path, ReadOnly: true}
}

func writable(name, path string) corev1.VolumeMount {
	return corev1.VolumeMount{Name: name, MountPath: path}
}

// basePart carries the home/git/worker variables, the workspace/state volumes
// and their server mounts.
func basePart(agent *kubeadpv1alpha1.Agent, cfg agentConfig, port int32) podPart {
	homeDir := ServerSessionHomePath
	envs := env(
		"HOME", homeDir,
		"SHELL", DefaultShell,
		"GIT_AUTHOR_NAME", "kubeadp",
		"GIT_AUTHOR_EMAIL", "kubeadp@localhost",
		"GIT_COMMITTER_NAME", "kubeadp",
		"GIT_COMMITTER_EMAIL", "kubeadp@localhost",
		"PATH", "/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin",
		"WORKSPACE_DIR", cfg.workspaceDir,
		"KUBEADP_API_TOKEN_FILE", KubeadpSecretMountPath+"/"+KubeadpAPITokenKey,
		"KUBEADP_AGENT_NAME", agent.Name,
		"AGENT_RUN_WORKSPACE_ROOT", cfg.workspaceDir,
		"AGENT_RUN_STATE_ROOT", ServerSessionMountPath,
		"AGENT_RUN_OPENCODE_PATH", "/usr/local/bin/opencode",
		"KUBEADP_SANDBOX_HOME", homeDir,
		"AGENT_RUN_API_LISTEN", fmt.Sprintf("0.0.0.0:%d", port),
		LivenessListenEnv, fmt.Sprintf("0.0.0.0:%d", port+LivenessPortOffset),
	)
	envs = append(envs, hostsEnv(effectiveAgentHosts(agent)))
	envs = append(envs, corev1.EnvVar{Name: "AGENT_RUN_DEFAULT_ENGINE", Value: cfg.resolveDefaultEngine()})
	return podPart{
		env: envs,
		volumes: []corev1.Volume{
			emptyDirVolume(ToolsVolumeName),
			claimVolume(WorkspaceVolumeName, ServerWorkspacePVCName(agent.Name)),
			configMapVolume(KubeadpWorkerConfigVolumeName, ServerWorkerConfigMapName(agent.Name), nil),
			configMapVolume(ProjectBanksVolumeName, ServerProjectBanksConfigMapName(agent.Name), boolPtr(true)),
			configMapVolume(CompactionVolumeName, ServerCompactionConfigMapName(agent.Name), boolPtr(true)),
			memoryVolume(accessRuntimeVolumeName),
			claimVolume(ServerSessionVolumeName, ServerSessionPVCName(agent.Name)),
		},
		mounts: []corev1.VolumeMount{
			writable(ToolsVolumeName, ToolsMountPath),
			writable(WorkspaceVolumeName, cfg.workspaceDir),
			{Name: KubeadpWorkerConfigVolumeName, MountPath: KubeadpWorkerConfigMountPath + "/config.toml", SubPath: "config.toml", ReadOnly: true},
			readOnly(ProjectBanksVolumeName, ProjectBanksMountPath),
			readOnly(CompactionVolumeName, CompactionMountPath),
			writable(accessRuntimeVolumeName, accessRuntimeMountPath),
			writable(ServerSessionVolumeName, ServerSessionMountPath),
		},
	}
}

// sandboxPart derives the sandbox read-only paths and the env allow-list from
// the context mounts, credentials and proxy.
func sandboxPart(cfg agentConfig, ctxFileMounts []fileMount, ctxDirMounts []dirMount, ctxGitMounts []gitMount) podPart {
	var envs []corev1.EnvVar
	roPaths := map[string]struct{}{
		filepath.Join(cfg.workspaceDir, ".kubeadp"): {},
		DefaultSkillsMountBase:                      {},
		DefaultPluginsMountBase:                     {},
		filepath.Dir(OpenCodeConfigPath):            {},
	}
	for _, fm := range ctxFileMounts {
		p := fm.filePath
		if !filepath.IsAbs(p) {
			p = filepath.Join(cfg.workspaceDir, p)
		}
		roPaths[filepath.Clean(p)] = struct{}{}
	}
	for _, dm := range ctxDirMounts {
		p := dm.dirPath
		if !filepath.IsAbs(p) {
			p = filepath.Join(cfg.workspaceDir, p)
		}
		roPaths[filepath.Clean(p)] = struct{}{}
	}
	workspaceClean := filepath.Clean(cfg.workspaceDir)
	for _, ev := range extraEnvVars(cfg) {
		if ev.Name == "KUBEADP_SANDBOX_RO_PATHS" && ev.Value != "" {
			for _, p := range strings.Split(ev.Value, ":") {
				p = strings.TrimSpace(p)
				if p != "" && filepath.IsAbs(p) && !hasDotDotElement(p) {
					roPaths[filepath.Clean(p)] = struct{}{}
				}
			}
		}
	}
	var roList []string
	for p := range roPaths {
		if p == workspaceClean || p == "/" {
			continue
		}
		roList = append(roList, p)
	}
	sort.Strings(roList)
	if len(roList) > 0 {
		envs = append(envs, corev1.EnvVar{Name: "KUBEADP_SANDBOX_RO_PATHS", Value: strings.Join(roList, ":")})
	}
	allow := []string{"OPENCODE_*"}
	for _, cred := range cfg.credentials {
		if cred.Env != nil && *cred.Env != "" {
			allow = append(allow, *cred.Env)
		}
	}
	if cfg.proxy != nil {
		allow = append(allow, "HTTP_PROXY", "http_proxy", "HTTPS_PROXY", "https_proxy", "NO_PROXY", "no_proxy")
	}
	for _, ev := range extraEnvVars(cfg) {
		if envNameDenied(ev.Name, ev.Value) {
			continue
		}
		allow = append(allow, ev.Name)
	}
	envs = append(envs, corev1.EnvVar{Name: "KUBEADP_SANDBOX_ENV_ALLOW", Value: strings.Join(uniqueStrings(allow), ",")})
	gitCreds, _ := planGitCredentials(ctxGitMounts)
	envs = append(envs, workerCredentialEnv(gitCreds)...)
	return podPart{env: envs}
}

// enginePart selects the engine config, permission, TUI config and MCP env.
func enginePart(cfg agentConfig) podPart {
	var envs []corev1.EnvVar
	if !configHasPermission(cfg.config) {
		envs = append(envs, corev1.EnvVar{Name: OpenCodePermissionEnvVar, Value: DefaultOpenCodePermission})
	}
	if !configIsEmpty(cfg.config) || len(cfg.skills) > 0 || hasServerPlugins(cfg.plugins) {
		envs = append(envs, corev1.EnvVar{Name: OpenCodeConfigEnvVar, Value: OpenCodeConfigPath})
	}
	if hasTUIPlugins(cfg.plugins) {
		envs = append(envs, corev1.EnvVar{Name: OpenCodeTUIConfigEnvVar, Value: OpenCodeTUIConfigPath})
	}
	if len(cfg.mcpServers) > 0 {
		envs = append(envs, mcpServersEnvVar(cfg.mcpServers))
	}
	return podPart{env: envs}
}

// identityPart adds the API-token secret, the mesh token and the server CA.
func identityPart(agent *kubeadpv1alpha1.Agent, sys systemConfig) podPart {
	var p podPart
	p.volumes = []corev1.Volume{secretVolume(KubeadpSecretVolumeName, KubeadpSecretNameFor(agent))}
	p.mounts = []corev1.VolumeMount{readOnly(KubeadpSecretVolumeName, KubeadpSecretMountPath)}
	p.volumes = append(p.volumes, corev1.Volume{Name: MeshTokenVolumeName, VolumeSource: corev1.VolumeSource{Projected: &corev1.ProjectedVolumeSource{Sources: []corev1.VolumeProjection{
		{ServiceAccountToken: &corev1.ServiceAccountTokenProjection{Audience: a2a.DefaultMeshAudience, ExpirationSeconds: &meshTokenExpirationSeconds, Path: MeshTokenKey}},
		{ServiceAccountToken: &corev1.ServiceAccountTokenProjection{Audience: a2a.DefaultServerAudience, ExpirationSeconds: &meshTokenExpirationSeconds, Path: ServerTokenKey}},
	}}}})
	p.mounts = append(p.mounts, readOnly(MeshTokenVolumeName, MeshTokenMountPath))
	p.env = env(
		OperatorURLEnvVar, operatorServerURL(sys.operatorURL, sys.clusterDomain),
		MeshSATokenFileEnvVar, MeshTokenMountPath+"/"+MeshTokenKey,
		"KUBEADP_NAMESPACE", agent.Namespace,
		"KUBEADP_TOKEN_FILE", MeshTokenMountPath+"/"+ServerTokenKey,
		A2AAuditEnvVar, a2aAuditEnvValue(sys),
	)
	if len(sys.serverCA) > 0 {
		p.volumes = append(p.volumes, configMapVolume(ServerCAVolumeName, ServerCAConfigMapName(agent.Name), nil))
		p.mounts = append(p.mounts, readOnly(ServerCAVolumeName, ServerCAVolumeMountPath))
		p.env = append(p.env, corev1.EnvVar{Name: ServerCAFileEnvVar, Value: ServerCAVolumeMountPath + "/" + ServerCAKey})
		p.annotations = map[string]string{ServerCAHashAnnotationKey: fmt.Sprintf("%x", sha256.Sum256(sys.serverCA))}
	}
	return p
}

// credentialsPart mounts secret-based credentials and their environment.
func credentialsPart(credentials []kubeadpv1alpha1.Credential) podPart {
	vols, mounts, envs, envFroms := buildCredentials(credentials)
	return podPart{volumes: vols, mounts: mounts, env: envs, envFrom: envFroms}
}

// contextPart mounts context files and directories and their init container.
func contextPart(agentCfg agentConfig, sysCfg systemConfig, contextConfigMap *corev1.ConfigMap, ctxFileMounts []fileMount, ctxDirMounts []dirMount, ctxGitMounts []gitMount) podPart {
	var p podPart
	var contextInitMounts []corev1.VolumeMount
	if contextConfigMap != nil {
		p.volumes = append(p.volumes, configMapVolume("context-files", contextConfigMap.Name, nil))
		contextInitMounts = append(contextInitMounts, readOnly("context-files", "/configmap-files"))
	}
	for i, dm := range ctxDirMounts {
		name := fmt.Sprintf("dir-mount-%d", i)
		p.volumes = append(p.volumes, configMapVolume(name, dm.configMapName, &dm.optional))
		contextInitMounts = append(contextInitMounts, readOnly(name, fmt.Sprintf("/configmap-dir-%d", i)))
	}
	if len(ctxFileMounts) > 0 || len(ctxDirMounts) > 0 {
		contextInit := buildContextInitContainer(agentCfg.workspaceDir, ctxFileMounts, ctxDirMounts, sysCfg)
		contextInit.VolumeMounts = append(contextInit.VolumeMounts, contextInitMounts...)
		contextInit.VolumeMounts = append(contextInit.VolumeMounts, writable(WorkspaceVolumeName, agentCfg.workspaceDir))
		if !configIsEmpty(agentCfg.config) || len(agentCfg.skills) > 0 || hasServerPlugins(agentCfg.plugins) {
			contextInit.VolumeMounts = append(contextInit.VolumeMounts, writable(ToolsVolumeName, ToolsMountPath))
		}
		externalDirs := map[string]struct{}{}
		for _, fm := range ctxFileMounts {
			if !isUnderPath(fm.filePath, agentCfg.workspaceDir) {
				dir := getParentDir(fm.filePath)
				if dir == ToolsMountPath {
					continue
				}
				externalDirs[dir] = struct{}{}
			}
		}
		var sortedExt []string
		for d := range externalDirs {
			sortedExt = append(sortedExt, d)
		}
		sort.Strings(sortedExt)
		for _, dir := range sortedExt {
			name := sanitizeVolumeName(dir)
			p.volumes = append(p.volumes, emptyDirVolume(name))
			contextInit.VolumeMounts = append(contextInit.VolumeMounts, writable(name, dir))
			p.mounts = append(p.mounts, writable(name, dir))
		}
		p.init = append(p.init, contextInit)
	}
	p.init = append(p.init, buildURLInitContainers(agentCfg, sysCfg)...)
	if len(ctxGitMounts) > 0 {
		p.env = append(p.env, gitSafeDirectoryEnvVars()...)
	}
	for _, fm := range ctxFileMounts {
		if fm.filePath == agentCfg.workspaceDir+"/"+ContextFileRelPath {
			p.env = append(p.env, corev1.EnvVar{Name: OpenCodeConfigContentEnvVar, Value: `{"instructions":["` + ContextFileRelPath + `"]}`})
			break
		}
	}
	return p
}

// repoSyncPart adds the once/loop repo-sync containers and shared volumes. A
// folder outside the workspace that a file context already brought is a volume
// of the pod (present) and is shared.
func repoSyncPart(agent *kubeadpv1alpha1.Agent, cfg agentConfig, ctxGitMounts []gitMount, present []corev1.Volume) podPart {
	var p podPart
	plan := planRepoSync(cfg.workspaceDir, ctxGitMounts)
	if len(plan.repos) == 0 {
		return p
	}
	var syncMounts []corev1.VolumeMount
	p.volumes = append(p.volumes, configMapVolume(RepoSyncConfigVolumeName, RepoSyncConfigMapName(agent.Name), nil))
	for _, dir := range plan.externalDirs(cfg.workspaceDir) {
		name := sanitizeVolumeName(dir)
		if !slices.ContainsFunc(slices.Concat(present, p.volumes), func(v corev1.Volume) bool { return v.Name == name }) {
			p.volumes = append(p.volumes, emptyDirVolume(name))
			p.mounts = append(p.mounts, writable(name, dir))
		}
		syncMounts = append(syncMounts, writable(name, dir))
	}
	p.init = append(p.init, buildRepoSyncContainer("--once", "kubeadp-agent", cfg.kubeadpImage, plan, cfg.workspaceDir, syncMounts, cfg))
	p.sidecars = append(p.sidecars, buildRepoSyncContainer("--loop", "kubeadp-agent", cfg.kubeadpImage, plan, cfg.workspaceDir, syncMounts, cfg))
	if script := plan.symlinkScript(); script != "" {
		p.cmd = "; " + script
	}
	return p
}

// pluginPart provisions plugin and MCP packages in an init container.
func pluginPart(cfg agentConfig, sys systemConfig) podPart {
	var p podPart
	if len(cfg.plugins) == 0 && len(cfg.mcpServers) == 0 {
		return p
	}
	p.init = append(p.init, buildPluginInitContainer(cfg.plugins, cfg.mcpServers, sys))
	p.volumes = append(p.volumes, emptyDirVolume(PluginsVolumeName))
	p.mounts = append(p.mounts, readOnly(PluginsVolumeName, DefaultPluginsMountBase))
	return p
}

// deployment folds the collected parts into the final Deployment object.
func deployment(agent *kubeadpv1alpha1.Agent, agentCfg agentConfig, sysCfg systemConfig, port int32, labels, annotations map[string]string, pod podPart, hasContextInit bool) *appsv1.Deployment {
	homeDir := ServerSessionHomePath
	agentCfg.config = withDefaultOpenCodeDisabledProviders(agentCfg.config, agentCfg.engine)
	initPrefix := "true" + pod.cmd
	ws := workspaceInitScript(agentCfg.workspaceDir, daemonCommand, agentCfg.projects, agentCfg.emptyProjects, homeDir)
	var command []string
	if !configIsEmpty(agentCfg.config) && !hasContextInit {
		command = []string{"sh", "-c", fmt.Sprintf("%s; cat > %s << 'KOCEOF'\n%s\nKOCEOF\n%s", initPrefix, OpenCodeConfigPath, string(agentCfg.config.Raw), ws)}
	} else {
		command = []string{"sh", "-c", fmt.Sprintf("%s; %s", initPrefix, ws)}
	}
	ports := buildContainerPorts(port, agentCfg.extraPorts)
	livenessPort := port + LivenessPortOffset
	ports = append(ports, corev1.ContainerPort{Name: "liveness", ContainerPort: livenessPort, Protocol: corev1.ProtocolTCP})
	container := corev1.Container{
		Name:            ServerContainerName,
		Image:           agentCfg.kubeadpImage,
		ImagePullPolicy: kubeadpImagePullPolicy(agentCfg.kubeadpImage),
		WorkingDir:      agentCfg.workspaceDir,
		Command:         command,
		Env:             pod.env,
		EnvFrom:         pod.envFrom,
		VolumeMounts:    pod.mounts,
		Ports:           ports,
		StartupProbe: &corev1.Probe{
			ProbeHandler:        corev1.ProbeHandler{HTTPGet: &corev1.HTTPGetAction{Path: ServerStartupHealthPath, Port: intstr.FromInt32(livenessPort), Scheme: corev1.URISchemeHTTP}},
			InitialDelaySeconds: DefaultStartupPeriodSeconds,
			PeriodSeconds:       DefaultStartupPeriodSeconds,
			TimeoutSeconds:      DefaultProbeTimeoutSeconds,
			FailureThreshold:    DefaultStartupFailureThreshold,
		},
		LivenessProbe: &corev1.Probe{
			ProbeHandler:     corev1.ProbeHandler{HTTPGet: &corev1.HTTPGetAction{Path: ServerStartupHealthPath, Port: intstr.FromInt32(livenessPort), Scheme: corev1.URISchemeHTTP}},
			PeriodSeconds:    DefaultLivenessPeriodSeconds,
			TimeoutSeconds:   DefaultLivenessTimeoutSeconds,
			FailureThreshold: DefaultLivenessFailureThreshold,
		},
		ReadinessProbe: &corev1.Probe{
			ProbeHandler:     corev1.ProbeHandler{HTTPGet: &corev1.HTTPGetAction{Path: ServerHealthPath, Port: intstr.FromInt32(port), Scheme: corev1.URISchemeHTTP}},
			PeriodSeconds:    DefaultReadinessPeriodSeconds,
			TimeoutSeconds:   DefaultProbeTimeoutSeconds,
			FailureThreshold: DefaultProbeFailureThreshold,
		},
	}
	if agentCfg.podSpec != nil && agentCfg.podSpec.Resources != nil {
		container.Resources = *agentCfg.podSpec.Resources
	} else {
		container.Resources = defaultResources()
	}
	if agentCfg.podSpec != nil && agentCfg.podSpec.SecurityContext != nil {
		container.SecurityContext = agentCfg.podSpec.SecurityContext
	} else {
		container.SecurityContext = defaultSecurityContext()
	}
	if agentCfg.podSpec != nil && agentCfg.podSpec.Lifecycle != nil {
		container.Lifecycle = agentCfg.podSpec.Lifecycle
	}
	if agentCfg.podSpec != nil && len(agentCfg.podSpec.ExtraVolumeMounts) > 0 {
		container.VolumeMounts = append(container.VolumeMounts, agentCfg.podSpec.ExtraVolumeMounts...)
	}
	initContainers := pod.init
	for i := range initContainers {
		if initContainers[i].SecurityContext == nil {
			initContainers[i].SecurityContext = defaultSecurityContext()
		}
	}
	sidecars := pod.sidecars
	for i := range sidecars {
		if agentCfg.caBundle != nil && (agentCfg.caBundle.ConfigMapRef != nil || agentCfg.caBundle.SecretRef != nil) {
			_, caMount, caEnv := buildCABundleVolumeMountEnv(agentCfg.caBundle)
			sidecars[i].VolumeMounts = append(sidecars[i].VolumeMounts, caMount)
			sidecars[i].Env = append(sidecars[i].Env, caEnv)
		}
		if agentCfg.proxy != nil {
			sidecars[i].Env = append(sidecars[i].Env, buildProxyEnvVars(agentCfg.proxy, sysCfg.clusterDomain)...)
		}
		sidecars[i].Env = append(sidecars[i].Env, agentCfg.extraEnv...)
		if agentCfg.systemContainers != nil {
			applyInitContainerOverrides(&sidecars[i], agentCfg.systemContainers.RepoSync)
		}
	}
	volumes := pod.volumes
	if agentCfg.podSpec != nil && len(agentCfg.podSpec.ExtraVolumes) > 0 {
		volumes = append(volumes, agentCfg.podSpec.ExtraVolumes...)
	}
	for i := range initContainers {
		if initContainers[i].TerminationMessagePolicy == "" {
			initContainers[i].TerminationMessagePolicy = corev1.TerminationMessageFallbackToLogsOnError
		}
	}
	podSpec := corev1.PodSpec{
		ServiceAccountName: agentCfg.serviceAccountName,
		InitContainers:     initContainers,
		Containers:         append([]corev1.Container{container}, sidecars...),
		Volumes:            volumes,
		RestartPolicy:      corev1.RestartPolicyAlways,
	}
	f := false
	podSpec.AutomountServiceAccountToken = &f
	if len(agentCfg.imagePullSecrets) > 0 {
		podSpec.ImagePullSecrets = agentCfg.imagePullSecrets
	}
	if agentCfg.podSpec != nil && agentCfg.podSpec.Scheduling != nil {
		if agentCfg.podSpec.Scheduling.NodeSelector != nil {
			podSpec.NodeSelector = agentCfg.podSpec.Scheduling.NodeSelector
		}
		if agentCfg.podSpec.Scheduling.Tolerations != nil {
			podSpec.Tolerations = agentCfg.podSpec.Scheduling.Tolerations
		}
		if agentCfg.podSpec.Scheduling.Affinity != nil {
			podSpec.Affinity = agentCfg.podSpec.Scheduling.Affinity
		}
	}
	if agentCfg.podSpec != nil && agentCfg.podSpec.RuntimeClassName != nil {
		podSpec.RuntimeClassName = agentCfg.podSpec.RuntimeClassName
	}
	var podSC *corev1.PodSecurityContext
	if agentCfg.podSpec != nil {
		podSC = agentCfg.podSpec.PodSecurityContext
	}
	podSpec.SecurityContext = defaultPodSecurityContextForPVC(podSC, true)
	replicas := int32(1)
	return &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: ServerDeploymentName(agent.Name), Namespace: agent.Namespace, Labels: labels},
		Spec: appsv1.DeploymentSpec{
			Replicas: &replicas,
			Strategy: appsv1.DeploymentStrategy{Type: appsv1.RecreateDeploymentStrategyType},
			Selector: &metav1.LabelSelector{MatchLabels: map[string]string{AgentLabelKey: agent.Name}},
			Template: corev1.PodTemplateSpec{ObjectMeta: metav1.ObjectMeta{Labels: labels, Annotations: annotations}, Spec: podSpec},
		},
	}
}

// BuildServerDeployment assembles an Agent's server Deployment.
func BuildServerDeployment(agent *kubeadpv1alpha1.Agent, agentCfg agentConfig, sysCfg systemConfig, contextConfigMap *corev1.ConfigMap, ctxFileMounts []fileMount, ctxDirMounts []dirMount, ctxGitMounts []gitMount, gitHashAnnotations map[string]string) *appsv1.Deployment {
	port := GetServerPort(agent)
	labels := getServerLabels(agent.Name)
	if agentCfg.podSpec != nil && agentCfg.podSpec.Labels != nil {
		maps.Copy(labels, agentCfg.podSpec.Labels)
	}
	annotations := gitHashAnnotations
	if agentCfg.podSpec != nil && len(agentCfg.podSpec.Annotations) > 0 {
		annotations = make(map[string]string, len(gitHashAnnotations)+len(agentCfg.podSpec.Annotations))
		maps.Copy(annotations, gitHashAnnotations)
		maps.Copy(annotations, agentCfg.podSpec.Annotations)
	}
	var pod podPart
	pod.add(
		basePart(agent, agentCfg, port),
		sandboxPart(agentCfg, ctxFileMounts, ctxDirMounts, ctxGitMounts),
		enginePart(agentCfg),
		identityPart(agent, sysCfg),
		credentialsPart(agentCfg.credentials),
		contextPart(agentCfg, sysCfg, contextConfigMap, ctxFileMounts, ctxDirMounts, ctxGitMounts),
	)
	pod.add(
		repoSyncPart(agent, agentCfg, ctxGitMounts, pod.volumes),
		pluginPart(agentCfg, sysCfg),
	)
	var every podEvery
	if agentCfg.caBundle != nil && (agentCfg.caBundle.ConfigMapRef != nil || agentCfg.caBundle.SecretRef != nil) {
		caVolume, caMount, caEnv := buildCABundleVolumeMountEnv(agentCfg.caBundle)
		pod.volumes = append(pod.volumes, caVolume)
		every.mounts = append(every.mounts, caMount)
		every.env = append(every.env, caEnv)
	}
	if agentCfg.proxy != nil {
		every.env = append(every.env, buildProxyEnvVars(agentCfg.proxy, sysCfg.clusterDomain)...)
	}
	pod.every = every
	pod.forEveryContainer()
	if otelEnabled(sysCfg.observability) {
		podNameEnv := corev1.EnvVar{Name: OtelPodNameEnvVar, ValueFrom: &corev1.EnvVarSource{FieldRef: &corev1.ObjectFieldSelector{FieldPath: "metadata.name"}}}
		for i := range pod.init {
			pod.init[i].Env = append(pod.init[i].Env, podNameEnv)
		}
		pod.env = append(pod.env, podNameEnv)
		injectOTelEnv(sysCfg.observability, types.NamespacedName{Namespace: agent.Namespace, Name: agent.Name}, pod.init, &pod.env)
	}
	applyExtraEnvAndSystemOverrides(pod.init, &pod.env, agentCfg)
	rendered := RenderWorkerConfig(agent, agentCfg.template, sysCfg.clusterConfig)
	pod.env = append(pod.env, rendered.EnvVars...)
	hasContextInit := len(ctxFileMounts) > 0 || len(ctxDirMounts) > 0
	if len(pod.annotations) > 0 {
		if annotations == nil {
			annotations = map[string]string{}
		}
		maps.Copy(annotations, pod.annotations)
	}
	return deployment(agent, agentCfg, sysCfg, port, labels, annotations, pod, hasContextInit)
}
