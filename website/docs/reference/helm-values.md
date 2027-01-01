# Helm values

Reference for all values of the `kubeadp` Helm chart, generated from `charts/kubeadp/values.yaml`.

## controller

Controller configuration

| Value | Default | Description |
|---|---|---|
| `controller.enabled` | `true` | Set to false for a server-only release (an extra dashboard next to the controller of another release). |
| `controller.image` | — | Container image for kubeadp (unified image with controller and server) |
| `controller.image.repository` | `ghcr.io/cjblackout/kubeadp` | — |
| `controller.image.pullPolicy` | `IfNotPresent` | — |
| `controller.image.tag` | `""` | Overrides the image tag whose default is the chart appVersion. |
| `controller.replicas` | `1` | Number of controller replicas (only 1 active with leader election) |
| `controller.logLevel` | `info` | Minimum severity the controller emits: debug, info, warn or error. |
| `controller.leaderElection` | — | Leader election times. The controller stops when it cannot renew its lease for renewDeadline, so an outage of the Kubernetes API shorter than that is survived. retryPeriod &lt; renewDeadline &lt; leaseDuration. |
| `controller.leaderElection.leaseDuration` | `60s` | — |
| `controller.leaderElection.renewDeadline` | `45s` | — |
| `controller.leaderElection.retryPeriod` | `5s` | — |
| `controller.quotaHeldRefreshInterval` | `10m` | How often the provider quota is read again for held Jobs, per provider account. |
| `controller.resources` | — | Resource limits and requests |
| `controller.resources.limits.cpu` | `500m` | — |
| `controller.resources.limits.memory` | `512Mi` | — |
| `controller.resources.requests.cpu` | `100m` | — |
| `controller.resources.requests.memory` | `128Mi` | — |
| `controller.serviceAccount` | — | Service account for the controller |
| `controller.serviceAccount.annotations` | `{}` | Annotations to add to the service account |
| `controller.serviceAccount.name` | `""` | The name of the service account to use. If not set, a name is generated using the fullname template |
| `controller.podSecurityContext` | — | Security context for controller pods |
| `controller.podSecurityContext.runAsNonRoot` | `true` | — |
| `controller.podSecurityContext.seccompProfile.type` | `RuntimeDefault` | — |
| `controller.securityContext.allowPrivilegeEscalation` | `false` | — |
| `controller.securityContext.readOnlyRootFilesystem` | `true` | — |
| `controller.securityContext.capabilities[0]` | `ALL` | — |
| `controller.nodeSelector` | `{}` | Node selector for controller pods |
| `controller.tolerations` | `[]` | Tolerations for controller pods |
| `controller.affinity` | `{}` | Affinity for controller pods |
| `controller.access` | — | Access grant policy: what the operator may grant to Agent, AgentSession and Job ServiceAccounts through spec.access. |
| `controller.access.grantAny` | `false` | When true the operator may bind any Role/ClusterRole and own any access rule. This makes the operator as powerful as a cluster administrator. When false only the roles named in grantableRoles may be bound and no own rules may be declared. |
| `controller.access.grantableRoles` | `[]` | Allow-list of roles the operator may bind when grantAny is false. Plain names match ClusterRoles only; "namespace/name" entries match Roles in that namespace only. |
| `controller.access.apiAudiences` | `[]` | Further audiences of the Kubernetes API server the operator may request access tokens for. Needed when the cluster uses its own service account issuer (kubectl get --raw /.well-known/openid-configuration). |
## webhook

Provider-quota admission webhook (Job CREATE). Re-reads the agent's provider quota at submission so the admission decision reflects the current quota: Warn returns an admission warning (the Job is created and held), Strict refuses the Job. An agent that does not answer means the quota is unreadable: Strict refuses, Warn holds the Job at the start gate. The serving certificate and CA are managed by the cert-controller rotator (nothing is hand-written); the Secret is pre-created empty so the pod can mount it before the first rotation. Only a controller that is down lets the creation pass (failurePolicy is Ignore).

| Value | Default | Description |
|---|---|---|
| `webhook.enabled` | `true` | — |
| `webhook.port` | `9443` | Port the webhook server listens on inside the controller pod. |
| `webhook.timeoutSeconds` | `10` | API-server timeout for the webhook call. The controller bounds its own agent call well below this so it can fall back to the stored snapshot. |
| `webhook.certDir` | `/tmp/k8s-webhook-server/serving-certs` | Directory (volume-mounted from the webhook Secret) holding the serving certificate. |
## agent

Agent configuration The operator creates a ServiceAccount for every Agent, session and job; give them extra rights with spec.access (see controller.access above). Default kubeadp-agent image for every Agent. Explicit Agent.spec.kubeadpImage still overrides this cluster default. Releases pin agent.image by digest; set digest to "" to select by tag instead (digest wins when both are set).

| Value | Default | Description |
|---|---|---|
| `agent.image.repository` | `ghcr.io/cjblackout/kubeadp-agent` | — |
| `agent.image.digest` | `sha256:212ebbad1e31a4c3eecc72a10c30c654bc502e04826ff1c5ce01b1626d659c68` | — |
| `agent.image.tag` | `""` | — |
| `agent.image.pullPolicy` | `IfNotPresent` | Image pull policy of the default image in agent and repo-sync containers (Always, IfNotPresent, or Never); an image that an Agent names itself follows its tag. |
## namespaceOverride

Namespace configuration

| Value | Default | Description |
|---|---|---|
## imagePullSecrets

Image pull secrets

| Value | Default | Description |
|---|---|---|
## commonLabels

Additional labels for all resources

| Value | Default | Description |
|---|---|---|
## commonAnnotations

Additional annotations for all resources

| Value | Default | Description |
|---|---|---|
## server

Server configuration (UI + API)

| Value | Default | Description |
|---|---|---|
| `server.enabled` | `true` | Whether to enable the UI server |
| `server.image` | — | Container image for the server (uses same image as controller) |
| `server.image.repository` | `ghcr.io/cjblackout/kubeadp` | — |
| `server.image.pullPolicy` | `IfNotPresent` | — |
| `server.image.tag` | `""` | Overrides the image tag whose default is the chart appVersion. |
| `server.replicas` | `1` | Number of server replicas |
| `server.logLevel` | `info` | Minimum severity the server emits: debug, info, warn or error. |
| `server.trustedProxyCIDRs` | `[]` | CIDRs (or IPs) of the reverse proxies / gateways in front of the server. Only for a request whose direct peer is in this list is X-Forwarded-For used as the client IP (share-link allowedIPs, rate limits); empty ignores forwarded headers, so behind a proxy every client then appears with the proxy address. |
| `server.containerPort` | `2746` | Service configuration Port the server listens on inside the Pod (unprivileged). |
| `server.service.type` | `ClusterIP` | — |
| `server.service.port` | `2746` | Port of the Service (targets the container port). |
| `server.service.annotations` | `{}` | Annotations of the Service, for example service.cilium.io/global: "true" to expose it across a Cilium cluster mesh. |
| `server.service.name` | `""` | Optional name of the Service (default &lt;release&gt;-server). |
| `server.tls` | — | Optional TLS for the server itself. When enabled the server listens HTTPS on the same port and every in-cluster caller (controller, agents) is switched to the https scheme automatically. |
| `server.tls.secretName` | `""` | Name of a Secret of type kubernetes.io/tls holding tls.crt and tls.key for the server. The certificate must cover the Service DNS name, both "&lt;release&gt;-server.&lt;namespace&gt;.svc" and its fully-qualified variant "&lt;release&gt;-server.&lt;namespace&gt;.svc.cluster.local" (for example managed with cert-manager). This chart does not create a certificate. Empty disables TLS. |
| `server.tls.caSecretName` | `""` | Optional Secret holding only the CA certificate that signed the server cert (key caKey), mounted into agent pods so they trust it. When empty, the CA is read from the tls Secret's own caKey (if present), otherwise system roots apply. A change to the CA cert rolls the agent pods so they pick it up (the controller annotates the pod template with a checksum of the CA). |
| `server.tls.caKey` | `"ca.crt"` | Key of the CA certificate inside the CA Secret (or the tls Secret when caSecretName is empty). |
| `server.auth` | — | Authentication configuration Enable when exposing the server externally (via Ingress or HTTPRoute) for agent proxy access. Uses Kubernetes TokenReview to validate Bearer tokens from kubeconfig. |
| `server.auth.enabled` | `true` | Enable dashboard and API login (ON by default). Set to false to turn login OFF completely. WARNING: When false, every client that can reach the server acts with the server ServiceAccount's permissions. Only disable login behind your own access control (such as a VPN or authenticating reverse proxy). |
| `server.auth.allowAnonymous` | `false` | Allow unauthenticated requests (for development only) |
| `server.auth.oidc` | — | Login with an external OIDC provider (for example Authelia). The server verifies the provider's ID tokens itself, so the Kubernetes API server does not need to trust the provider; the user is impersonated with prefixed names (usernamePrefix / groupsPrefix, mandatory) and Kubernetes RBAC applies, e.g. a ClusterRoleBinding to the group "oidc:admins". ServiceAccount tokens keep working. |
| `server.auth.oidc.enabled` | `false` | — |
| `server.auth.oidc.issuer` | `""` | — |
| `server.auth.oidc.discoveryUrl` | `""` | Optional: where the server fetches the discovery document when it reaches the provider on another address than the public issuer (for example an in-cluster Service). The document's issuer must equal `issuer`. |
| `server.auth.oidc.clientId` | `""` | — |
| `server.auth.oidc.redirectUrl` | `""` | Public URL of the callback: https://&lt;dashboard host&gt;/auth/callback |
| `server.auth.oidc.scopes` | `[profile, email, groups, offline_access]` | offline_access gives a long-lived refresh token; a provider that refuses it for a user is retried without it. |
| `server.auth.oidc.usernameClaim` | `preferred_username` | — |
| `server.auth.oidc.groupsClaim` | `groups` | — |
| `server.auth.oidc.usernamePrefix` | `"oidc:"` | — |
| `server.auth.oidc.groupsPrefix` | `"oidc:"` | — |
| `server.auth.oidc.allowedGroups` | `[]` | Only these groups (raw names) are taken from the token; empty takes all. |
| `server.auth.oidc.requiredGroups` | `[]` | A login fails (403) unless the user has one of these groups (raw names). |
| `server.auth.oidc.requiredClaims` | `{}` | claim: value pairs that must match (dotted path; a list claim must contain the value). |
| `server.auth.oidc.extraAudiences` | `[]` | Accept tokens issued to these other clients of the provider too (for example a CLI plugin). |
| `server.auth.oidc.allowUnverifiedEmail` | `false` | Allow an email username claim whose email_verified is not true. |
| `server.auth.oidc.authParams` | `{}` | Extra authorization request parameters, for example \{prompt: login, acr_values: "2"\}. |
| `server.auth.oidc.sessionLifetime` | `12h` | Absolute lifetime of a login; refreshing does not extend it. |
| `server.auth.oidc.postLogoutRedirectUrl` | `""` | Where the provider sends the browser after logout (default: the dashboard root). |
| `server.auth.oidc.secretName` | `""` | Secret with the cookie key (required, &gt;= 32 random bytes; several comma separated keys, newest first, allow rotation) and the optional client secret. |
| `server.auth.oidc.cookieSecretKey` | `cookie-secret` | — |
| `server.auth.oidc.clientSecretKey` | `client-secret` | — |
| `server.auth.oidc.caSecretName` | `""` | Secret (key ca.crt) with the CA that signed the issuer's certificate, if private. |
| `server.ingress` | — | Ingress configuration |
| `server.ingress.enabled` | `false` | — |
| `server.ingress.className` | `""` | — |
| `server.ingress.annotations` | `{}` | The agent proxy uses SSE (Server-Sent Events) for streaming. Depending on your gateway controller, you may need to add annotations it to disable response buffering and increase timeouts. |
| `server.ingress.hosts[0].host` | `kubeadp.local` | — |
| `server.ingress.hosts[0].paths[0].path` | `/` | — |
| `server.ingress.hosts[0].paths[0].pathType` | `Prefix` | — |
| `server.ingress.tls` | `[]` | — |
| `server.route` | — | route (map) allows configuration of HTTPRoute resources Requires Gateway API resources and suitable controller installed within the cluster Ref. https://gateway-api.sigs.k8s.io/guides/http-routing/  The agent proxy uses SSE (Server-Sent Events) for streaming. Depending on your gateway controller, you may need to configure it to disable response buffering and increase timeouts. |
| `server.route.main.enabled` | `false` | Enable this route |
| `server.route.main.apiVersion` | `""` | ApiVersion set by default to "gateway.networking.k8s.io/v1" |
| `server.route.main.kind` | `""` | kind set by default to HTTPRoute |
| `server.route.main.annotations` | `{}` | Annotations to attach to the HTTPRoute resource |
| `server.route.main.labels` | `{}` | Labels to attach to the HTTPRoute resource |
| `server.route.main.parentRefs` | `[]` | ParentRefs refers to resources this HTTPRoute is to be attached to (Gateways) |
| `server.route.main.hostnames` | `[]` | Hostnames (templated) defines a set of hostnames that should match against the HTTP Host header to select a HTTPRoute used to process the request |
| `server.route.main.additionalRules` | `[]` | additionalRules (templated) allows adding custom rules to the route |
| `server.route.main.filters` | `[]` | Filters define the filters that are applied to requests that match this rule |
| `server.route.main.matches` | — | Matches define conditions used for matching the rule against incoming HTTP requests |
| `server.route.main.matches[0].path.type` | `PathPrefix` | — |
| `server.route.main.matches[0].path.value` | `/` | — |
| `server.route.main.httpsRedirect` | `false` | httpsRedirect adds a filter for redirecting to https (HTTP 301 Moved Permanently). To redirect HTTP traffic to HTTPS, you need to have a Gateway with both HTTP and HTTPS listeners. Matches and filters do not take effect if enabled. Ref. https://gateway-api.sigs.k8s.io/guides/http-redirect-rewrite/ |
| `server.resources` | — | Resource limits and requests |
| `server.resources.limits.cpu` | `500m` | — |
| `server.resources.limits.memory` | `256Mi` | — |
| `server.resources.requests.cpu` | `100m` | — |
| `server.resources.requests.memory` | `128Mi` | — |
| `server.serviceAccount` | — | Service account for the server |
| `server.serviceAccount.annotations` | `{}` | Annotations to add to the service account |
| `server.serviceAccount.name` | `""` | The name of the service account to use. If not set, a name is generated using the fullname template |
| `server.podSecurityContext` | — | Security context for server pods |
| `server.podSecurityContext.runAsNonRoot` | `true` | — |
| `server.podSecurityContext.seccompProfile.type` | `RuntimeDefault` | — |
| `server.securityContext.allowPrivilegeEscalation` | `false` | — |
| `server.securityContext.readOnlyRootFilesystem` | `true` | — |
| `server.securityContext.capabilities[0]` | `ALL` | — |
| `server.nodeSelector` | `{}` | Node selector for server pods |
| `server.tolerations` | `[]` | Tolerations for server pods |
| `server.affinity` | `{}` | Affinity for server pods |
| `server.portForward` | — | Port-forward RBAC configuration Creates a Role/RoleBinding to allow specific subjects to port-forward the UI server (kubectl port-forward svc/kubeadp-server). |
| `server.portForward.enabled` | `false` | — |
| `server.portForward.subjects` | `[]` | — |
## tracker

External task-tracker bridge (e.g. Vikunja) Runs as a single replica with strategy Recreate using the controller image.

| Value | Default | Description |
|---|---|---|
| `tracker.enabled` | `false` | Enable the tracker-bridge Deployment, Service, ConfigMap, ServiceAccount and namespaced Roles |
| `tracker.logLevel` | `info` | Minimum severity the tracker bridge emits: debug, info, warn or error. |
| `tracker.containerPort` | `8090` | HTTP listen port for incoming webhooks |
| `tracker.httpTimeout` | `15s` | Timeout for tracker API calls and webhook processing |
| `tracker.secretName` | `""` | Secret containing the webhook signing secret and per-agent API tokens |
| `tracker.webhookSecretKey` | `webhook-secret` | Key in secretName holding the webhook signing secret |
| `tracker.service` | — | Service configuration |
| `tracker.service.type` | `ClusterIP` | — |
| `tracker.service.port` | `8090` | — |
| `tracker.service.annotations` | `{}` | — |
| `tracker.config` | — | Bridge YAML configuration rendered into a ConfigMap |
| `tracker.config.tracker.type` | `vikunja` | — |
| `tracker.config.tracker.url` | `""` | — |
| `tracker.config.allowedAuthors` | `[]` | — |
| `tracker.config.agents` | `[]` | — |
| `tracker.config.labels.inProgress` | `in-progress` | — |
| `tracker.config.labels.review` | `review` | — |
| `tracker.config.labels.failed` | `failed` | — |
| `tracker.resources` | — | Resource limits and requests |
| `tracker.resources.limits.cpu` | `200m` | — |
| `tracker.resources.limits.memory` | `128Mi` | — |
| `tracker.resources.requests.cpu` | `50m` | — |
| `tracker.resources.requests.memory` | `64Mi` | — |
| `tracker.serviceAccount` | — | Service account for the tracker bridge |
| `tracker.serviceAccount.annotations` | `{}` | — |
| `tracker.serviceAccount.name` | `""` | — |
| `tracker.podSecurityContext` | — | Security context (same defaults as the server deployment) |
| `tracker.podSecurityContext.runAsNonRoot` | `true` | — |
| `tracker.podSecurityContext.seccompProfile.type` | `RuntimeDefault` | — |
| `tracker.securityContext.allowPrivilegeEscalation` | `false` | — |
| `tracker.securityContext.readOnlyRootFilesystem` | `true` | — |
| `tracker.securityContext.capabilities[0]` | `ALL` | — |
| `tracker.nodeSelector` | `{}` | — |
| `tracker.tolerations` | `[]` | — |
| `tracker.affinity` | `{}` | — |
## kubeadpConfig

KubeadpConfig - system-level configuration This creates a default KubeadpConfig in the release namespace

| Value | Default | Description |
|---|---|---|
| `kubeadpConfig.create` | `true` | Whether to create the default KubeadpConfig |
| `kubeadpConfig.clusterDomain` | `""` | Cluster domain name (e.g., "cluster.local") This is used for constructing in-cluster service URLs. If not specified, "cluster.local" is used as the default. |
| `kubeadpConfig.systemImage` | — | System image configuration for internal components (context-init, url-fetch, plugin-init) |
| `kubeadpConfig.systemImage.image` | `""` | Image to use (empty = use controller image) |
| `kubeadpConfig.systemImage.imagePullPolicy` | `IfNotPresent` | Image pull policy |
| `kubeadpConfig.observability` | — | OpenTelemetry observability configuration When enabled, the controller injects OTLP environment variables into agent Pods so that OpenCode's built-in OTel support is activated automatically. kubeadp produces OTLP data; the user's Collector collects, processes, and stores it. |
| `kubeadpConfig.observability.openTelemetry.enabled` | `false` | Enable OpenTelemetry telemetry for agent Pods |
| `kubeadpConfig.observability.openTelemetry.endpoint` | `""` | - Gateway mode:  http://otel-collector.observability:4318 - Sidecar mode:  http://localhost:4318 - External SaaS: https://api.honeycomb.io Note: OpenCode uses OTLP/HTTP (port 4318), not gRPC (port 4317). |
| `kubeadpConfig.observability.openTelemetry.headers` | `{}` | Optional headers for collector authentication (e.g., SaaS API keys). Values can be inline or resolved from a Secret via valueFrom.secretKeyRef. |
| `kubeadpConfig.observability.openTelemetry.enableLLMTraces` | `false` | Inject experimental.openTelemetry into OpenCode config to enable LLM call traces with GenAI semantic conventions (model, tokens, latency). |
| `kubeadpConfig.observability.openTelemetry.recordContent` | `false` | Whether to record full prompt/response content on LLM spans. Default false; set true only in trusted environments. |
| `kubeadpConfig.observability.openTelemetry.resourceAttributes` | `{}` | Additional resource attributes for all spans. The controller also automatically injects: kubeadp.job.name, kubeadp.job.namespace, kubeadp.agent.name, k8s.namespace.name, k8s.pod.name. |
| `kubeadpConfig.workerDefaults` | — | Cluster-wide defaults for the worker (the daemon that runs jobs and hosts sessions). A field neither the Agent nor its template sets inherits the value here. Precedence: Agent &gt; template &gt; workerDefaults &gt; built-in defaults. A field left null is not set. |
| `kubeadpConfig.workerDefaults.gcMaxAgeDays` | `null` | Maximum age in days before finished jobs are garbage collected. |
| `kubeadpConfig.workerDefaults.stallMinutes` | `null` | Inactivity in minutes before a job is flagged stalled (legacy knob; stallPolicy below supersedes it). |
| `kubeadpConfig.workerDefaults.stallPolicy` | — | Stalled-job handling policy: enabled (default true; false only warns), threshold (inactivity before a job is considered stalled, default 20m), maxRetries (stalled attempts before abort, 0 aborts on the first stall, default 2), backoff (initial delay before acting, doubles per attempt, default 1m), backoffMax (cap on the doubled backoff, default 10m). |
| `kubeadpConfig.workerDefaults.launchTimeoutSecs` | `null` | Seconds to wait for the engine to launch before the job fails. |
| `kubeadpConfig.workerDefaults.shutdownGraceSecs` | `null` | Seconds of grace for job processes to finish on stop before they are killed. |
| `kubeadpConfig.workerDefaults.defaultEffort` | `null` | Default reasoning effort of a job (e.g. "low", "medium", "high"). |
| `kubeadpConfig.workerDefaults.maxRuntime` | `null` | Maximum runtime of a job (e.g. "2h", "30m"). |
| `kubeadpConfig.workerDefaults.proxy` | `null` | Proxy settings of the worker (http, https, noProxy); each entry is an inline value or a secretKeyRef. |
| `kubeadpConfig.workerDefaults.hindsight` | `null` | Hindsight memory settings (enabled, tag, url, profile, autoRecall, autoRetain, turnSync). url is the Hindsight API base URL that jobs and the per-turn session memory save to; the API key comes from apiKeySecretRef (a Secret) and is never set inline. turnSync enables the per-turn memory sync of sessions. |
| `kubeadpConfig.workerDefaults.a2a` | `null` | Messages between agents, sessions and jobs (enabled, liveStdin, ackSecs, forceSecs, echo, ...). |
| `kubeadpConfig.agentDefaults` | `{}` | Values of every Agent that neither the Agent nor its template sets (workspaceDir, podSpec, caBundle, imagePullSecrets). |
| `kubeadpConfig.jobDefaults` | `{}` | Values of every Job that neither the Job nor its Agent sets. |
| `kubeadpConfig.proxy` | `{}` | Proxy of every pod (httpProxy, httpsProxy, noProxy). |
| `kubeadpConfig.cleanup` | `{}` | Removal of finished Jobs (ttlSecondsAfterFinished, maxRetainedJobs). |
| `kubeadpConfig.a2a` | `{}` | Messages between agents, sessions and jobs. audit.enabled records who sent or read what, and the decision, without message content. |
## rbac

| Value | Default | Description |
|---|---|---|
| `rbac.examples.enabled` | `false` | — |
## hooks

Helm lifecycle hooks

| Value | Default | Description |
|---|---|---|
| `hooks.preflight.enabled` | `true` | Run pre-install/pre-upgrade checks (CRD currency, Agent.spec.teamRef, and the upgrade prerequisites: removed fields, missing engines/models, reserved Project names) |
| `hooks.preflight.activeDeadlineSeconds` | `120` | Active deadline and backoff limit so a failing/unpullable hook cannot hang |
| `hooks.preflight.backoffLimit` | `1` | — |
| `hooks.preDelete.enabled` | `true` | Remove operator finalizers from Jobs before uninstall so deletion does not hang |
| `hooks.preDelete.activeDeadlineSeconds` | `120` | — |
| `hooks.preDelete.backoffLimit` | `1` | — |
