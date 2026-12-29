---
title: Quick start
description: Install kubeadp with Helm, open the console, finish your first Job, and clean up afterwards.
---

This guide takes you from an empty Kubernetes cluster to a finished Job using the free `opencode/big-pickle` model, so no API key is required. Use it to verify an installation before configuring real repositories, paid models, or team access. If you stop halfway through, delete the `demo` namespace and Helm release as shown at the end so nothing remains running.

## Prerequisites

You need a Kubernetes cluster (1.28 or newer), `kubectl` configured for that cluster, and Helm 3.8 or newer.

## 1. Install kubeadp

Install the Helm chart into the `kubeadp-system` namespace with the web console and REST server enabled:

```bash
helm install kubeadp oci://ghcr.io/cjblackout/helm-charts/kubeadp \
  --namespace kubeadp-system --create-namespace \
  --set server.enabled=true
```

Check that both pods are ready:

```bash
kubectl get pods -n kubeadp-system
```

Both `kubeadp-controller` and `kubeadp-server` show `1/1 Running` when the installation succeeded.

## 2. Open the console and sign in

Forward the server port to your workstation:

```bash
kubectl port-forward -n kubeadp-system svc/kubeadp-server 2746:2746
```

Open `http://localhost:2746`. The server requires sign-in by default; for a quick evaluation, create a ServiceAccount token and paste it into the sign-in screen:

```bash
kubectl create serviceaccount dashboard-admin -n kubeadp-system
kubectl create clusterrolebinding dashboard-admin \
  --clusterrole=cluster-admin --serviceaccount=kubeadp-system:dashboard-admin
kubectl create token dashboard-admin -n kubeadp-system
```

When sign-in succeeds, the console opens the **Dashboard** page with the namespace selector in the header.

:::warning Use least-privilege roles outside evaluation
Binding `cluster-admin` grants full cluster access. For shared clusters, configure OIDC and scoped roles; see [Sign-in](operator-guide/sign-in.md) and [Permissions](operator-guide/permissions.md).
:::

## 3. Create a Team, Project, Agent, and Job

A Team and a Project must exist before you create an Agent. Save the following manifest as `quick-start.yaml`:

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: Team
metadata:
  name: platform
  namespace: demo
spec:
  displayName: Platform
---
apiVersion: kubeadp.io/v1alpha1
kind: Project
metadata:
  name: sandbox
  namespace: demo
spec:
  displayName: Sandbox
---
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: dev-agent
  namespace: demo
spec:
  teamRef:
    name: platform
  projects:
    - name: sandbox
  workspaceDir: /workspace
---
apiVersion: kubeadp.io/v1alpha1
kind: Job
metadata:
  name: hello-world
  namespace: demo
spec:
  agentRef:
    name: dev-agent
  project: sandbox
  model: opencode/big-pickle
  description: Say hello and list the tools available in this environment.
```

Create the namespace and apply the file:

```bash
kubectl create namespace demo
kubectl apply -f quick-start.yaml
```

You see `created` for the `Team`, `Project`, `Agent`, and `Job`. You can create the same resources in the console by clicking the red + button on **Teams**, **Projects**, **Agents**, and **Jobs**.

## 4. Follow the Job to completion

**Console**

1. Select `demo` in the **header** namespace selector.
2. Open **Jobs** in the sidebar and click `hello-world`.
3. Follow the live state, transcript, and logs until the status reaches `Completed`.

When it finishes, the **Overview** tab shows `Completed` and the **Transcript** tab shows the Agent's reply.

**kubectl and CLI**

```bash
kubectl get jobs.kubeadp.io -n demo -w
kubeadp-cli job logs hello-world -n demo
```

The `JOB ID` column shows the 12-character worker job ID once the Agent accepts the Job.

## If the Job does not finish

- Stays `Pending` or `Queued`: check the Agent status and condition message—see [Problems](user-guide/problems.md).
- Fails with `ProjectNotAttached`, `AgentNotFound`, or `SubmitFailed`: fix the spec or verify the Agent pod is ready—see [Troubleshooting](operator-guide/troubleshooting.md).
- Stops with `Completed` / `Timeout` or `JobStalled`: inspect **Transcript** and **Logs**, then retry from the **Actions** menu—see [Follow a job](user-guide/follow-a-job.md).

## Remove everything

Delete the demo resources, evaluation binding, and Helm release when you are done:

```bash
kubectl delete namespace demo
kubectl delete clusterrolebinding dashboard-admin
kubectl delete serviceaccount dashboard-admin -n kubeadp-system
helm uninstall kubeadp -n kubeadp-system
kubectl delete namespace kubeadp-system
```

The namespaces disappear once their pods and finalizers finish cleaning up.

## Next steps

- [Dashboard](user-guide/dashboard.md) — find your way around the console.
- [Jobs](user-guide/jobs.md) — pass repositories, branches, models, and inputs to a Job.
- [Results](user-guide/results.md) — review the diff, commit, export, or push changes to a pull request.
- [Install](operator-guide/install.md) — production Helm values, TLS, and upgrades.
