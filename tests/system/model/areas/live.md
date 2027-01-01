# Coverage area: live (the fields the operator carries to a delivered place)

This is the ledger for the **live** area of the single stress test.  A point
counts only when a **case that passes on the deployed test cluster** proves it
with `ctx.prove`.  The live area owns every CRD spec field of the cluster-resource
CRDs that no other area owns: **Agent, AgentTemplate, KubeadpConfig, Project,
Team, Job and A2APolicy** (AgentSession is the sessions area; the CronJob
`jobTemplate` is the schedule group, since it becomes a Job).

A spec field is covered in one of two ways, and the split is the subject of the
area:

- **with a place** -- the operator carries the value to a running place (an
  environment variable of the agent pod, a mounted file, a field of the agent
  Deployment, a Secret or ConfigMap the controller made, the agent daemon's
  answer).  These are **field rows**: one `contract.Row` per field, proven by a
  field probe that reads the value back from the delivered place.
- **behaviour** -- the value is acted on by the controller (scheduling, quota,
  standby, compaction, A2A policy, the orchestrator) rather than carried to a
  static place.  These get **no field row**; they are proven by the area's
  scenarios (the journeys that set the field and observe the behaviour).

## The model files (`model/rows/`)

- **`live_values.py`** -- the values.  For every field, two good values and a
  bad one, derived from the CRD schema (and the CEL rules): accepted by the
  offline validator, the bad one refused.  `self_check()` reports them.
- **`live_arrivals.py`** -- where each field's value arrives.  A data table that
  names the **place** (one of a fixed set of kinds) and the **conversion** on the
  way, from the operator code (`server_builder.go` / `pod_builder.go` /
  `orchestrator.go`, the mounted `config.json`, the credentials build, the
  template merge).  A field with no carrier is **behaviour**.  AgentTemplate,
  KubeadpConfig and Project values arrive at the **agent** (merged by
  `template_merge.go` / `agentDefaults` / the project controller); the Agent's
  own value wins.
- **`live_probes.py`** -- the probes, one per place kind.  Each reads the value
  back from the delivered place (the running pod, or an object the controller
  made) and returns `(seen, wanted)`; it never reads the object that was written
  or `world.shown()`.  Every probe fails on `runner/idle_product.py` (a product
  that stores and shows every value but delivers nothing): that idle failure is
  the planted-fault demonstration -- the operator wrote the field but dropped it,
  and the probe sees the drop.
- **`live.py`** -- the generator.  For each with-place field, one `Row`: the
  values from `live_values`, the probe for the field's place kind, and the effect
  below.

## The place kinds and their probes

| place kind      | probe                | the delivered place                                        |
|-----------------|----------------------|------------------------------------------------------------|
| `env`           | `live_env`           | an env var of the running agent pod (`/proc/1/environ`)    |
| `config_file`   | `live_config_file`   | a key in the mounted `config.json` (read + parsed in pod)  |
| `mount`         | `live_mount`         | a file/dir present in the pod (a context, repo, skill)     |
| `deployment`    | `live_deployment`    | a field of the agent's server Deployment                    |
| `configmap`     | `live_configmap`     | a field of a ConfigMap the controller made (configRef)     |
| `secret`        | `live_secret`        | a field of a Secret the controller made (credentials)      |
| `daemon_answer` | `live_daemon_answer` | a field of the agent daemon's REST answer (run model, A2A) |

## The effect (a first pass)

- **Agent, AgentTemplate, KubeadpConfig**: `restart` -- the value is carried to
  the agent server pod, so it takes effect when the pod runs with the new spec.
- **Job**: `next run` -- the run takes the value on its next start.
- **A2APolicy, Project**: `now` -- enforced or delivered without restarting the
  agent.

The exact effect (and the per-field conversions, object names and sub-paths) is
a **first pass**: the life-walker confirms each as it first runs the rows against
a cluster and refines the ones a restart does not actually deliver.

## The numbers

- **111 field rows** (the with-place fields): A2APolicy 1, Agent 40,
  AgentTemplate 39, Job 15, KubeadpConfig 12, Project 4.  By place: env 43, mount
  28, configmap 14, deployment 11, config_file 10, secret 3, daemon_answer 2.
- **behaviour** (no field row; proven by scenarios): the remaining fields of the
  seven kinds.
- **5 free-form** fields (no deterministic schema value) are skipped until the
  life-walker names them.

## Verification

`python3 tests/system/runner/test_contract.py` checks that every row names a
catalogue field, a registered probe, a valid effect and two distinct values, that
every probe is used, and that **every probe fails on the idle product** (nothing
passes on a product that shows and does nothing).  The rows are proven against a
live cluster by the life-walker; until then the area declares the model (values,
places, probes, effects) without weakening it.
