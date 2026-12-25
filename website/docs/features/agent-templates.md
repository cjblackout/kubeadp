# Agent Templates

An `AgentTemplate` is a type of Agent: an engine, a role and the settings that belong to them. An `Agent` is an instance of a template and sets only what is its own, for example its name, team, projects and volumes. A Job never uses a template; it runs on an Agent.

## Creating a Template

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: AgentTemplate
metadata:
  name: opencode-worker
spec:
  engine: opencode
  hosts: [jobs]
  teamRef:
    name: platform        # optional: only for Agents of this team
  credentials:
    - name: model-key
      env: MODEL_API_KEY
      secretRef:
        name: model-creds
        key: api-key
  contexts:
    - name: coding-standards
      type: Text
      text: "Follow the coding standards of the team."
  plugins:
    - name: cc-safety-net
  config:
    model: anthropic/claude-sonnet-4-5
  maxConcurrentJobs: 3
```

Name the `engine`. A template without one is read as a template for the default engine and says so in its `Ready` condition.

### Who Can Use a Template

| Field | The template is for |
|-------|---------------------|
| none | every Agent of the namespace |
| `teamRef` | the Agents of this team |
| `projectRef` | the Agents that belong to this project |

A template names a team or a project, not both. Creating and changing templates is a matter of the usual Kubernetes RBAC for `agenttemplates`.

## Creating an Agent from a Template

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: my-agent
spec:
  templateRef:
    name: opencode-worker
    omit: ["coding-standards"]   # entries of the template this Agent does not take
  teamRef:
    name: platform
  persistence:
    workspace:
      size: 20Gi
```

The Agent takes the engine of its template and inherits `spec.hosts` when it does not set its own. Changing `spec.hosts` on the template applies to inheriting Agents only when no running Jobs or Sessions would be lost.

### The Condition `TemplateValid`

An Agent that may not use its template gets `TemplateValid=False`. Its running pod stays as it is and keeps accepting Jobs, but no change reaches it until the cause is fixed.

| Reason | Cause |
|--------|-------|
| `TemplateNotFound` | no template of this name in the namespace |
| `EngineMismatch` | the Agent names another engine than the template |
| `RoleMismatch` | the Agent has another role than the template |
| `OtherTeam`, `OtherProject` | the template is reserved for another team or project |

## Which Value Applies

The order is: Agent, template, platform defaults (`KubeadpConfig.spec.agentDefaults`), built-in default.

| Kind of value | Rule |
|---------------|------|
| Single values (`workspaceDir`, `kubeadpImage`, `proxy`, `caBundle`, ...) | the first one that is set |
| Lists with named entries (`credentials`, `contexts`, `skills`, `plugins`, `extraPorts`, `imagePullSecrets`) | combined; on the same name the Agent's entry is used |
| `config`, `configRef` | the Agent's own engine configuration replaces the one of the template completely |
| `podSpec`, `persistence`, `quota`, `worker`, `orchestrator` | field by field |

Two entries are also the same when they need the same place in the pod: credentials for one environment variable or path, contexts with one mount path, ports with one number. Plugins are compared without their version, so an Agent can use another version of a plugin of its template.

`status.inherited` of the Agent lists every value it does not set itself and where it comes from:

```bash
kubectl get agent my-agent -o jsonpath='{range .status.inherited[*]}{.from}{"\t"}{.field}{"\n"}{end}'
```

The dashboard shows the same list on the overview of the Agent.

### Platform Defaults

Settings that every Agent of the cluster shares belong into the `KubeadpConfig`, so that templates do not repeat them:

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: KubeadpConfig
metadata:
  name: cluster
spec:
  proxy:
    httpsProxy: http://proxy.example.com:8080
  agentDefaults:
    workspaceDir: /workspace
    podSpec:
      scheduling:
        nodeSelector:
          kubernetes.io/arch: amd64
      resources:
        requests: {cpu: 100m, memory: 1Gi}
```

A change of the defaults or of a template reaches every Agent that uses it; worker Agents with running Jobs wait for their end (see the `UpdatePending` condition).

## Fields Only an Agent Has

`templateRef`, `teamRef` (membership), `projects`, `profile`, `port`, `suspend`, `standby`, `share`, `access`.

## Finding the Agents of a Template

Agents carry the label `kubeadp.io/agent-template: <name>`:

```bash
kubectl get agents -l kubeadp.io/agent-template=opencode-worker
```
