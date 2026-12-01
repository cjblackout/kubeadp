# ADR 0044: Declarative Sessions and the Operator-Daemon Control Plane

## Status
Accepted

## Context
Interactive `AgentSession`s on an orchestrator are declared in Kubernetes and rendered by the
operator into a single generated ConfigMap (`<agent>-orchestrator-config`) that is baked into
the orchestrator pod. The `kubeadp-agent` daemon reads that supervisor configuration **once,
at daemon start**. The rendered ConfigMap is hash-annotated on the pod template
(`kubeadp.io/orchestrator-config-hash`), so *any* change to *any* session — adding one,
removing one, or editing an unrelated field — produces a new hash and rolls the pod.

Because sessions are long-lived, this is expensive and disruptive:

- Editing session B restarts session A, C, and every other supervised session on the same
  orchestrator.
- Even a no-op-ish change (a status-related field, a cosmetic edit) rolls the pod.
- The ConfigMap is a write-only snapshot from the daemon's point of view: the operator has no
  way to add, remove, or reconfigure a single session on a running daemon.

ADR 0012 deferred a session API until the worker runtime was production-validated. With the
worker runtime established (ADR 0042) and the unified worker API surface in place (ADR 0043),
the daemon can now own declarative session state itself.

## Decision

### 1. Session lifecycle moves onto the daemon API

The daemon gains the write side of the existing read-only session API:

- `PUT /api/v1/sessions/{name}` — create or replace a session with the rendered session
  configuration. Replacing an existing session reconfigures it in place where the engine
  supports it, otherwise it restarts only that session.
- `DELETE /api/v1/sessions/{name}` — stop and remove a session.

Both are persisted in the daemon's **state store**, so sessions survive daemon and pod
restarts without the operator re-applying anything. The daemon is the source of truth for
*live* session state; the `AgentSession` CR remains the source of truth for *desired* state.

### 2. `config_hash` and `source`

Every session record carries:

- `config_hash` — the hash of the session's rendered configuration, so the operator can tell
  whether the daemon's copy is up to date with the CR without re-sending it.
- `source` — either `file` (rendered from the supervisor config file, the legacy path) or
  `api` (applied over the daemon API). The daemon reports `source` in `GET /api/v1/sessions`
  and refuses an API write against a `file`-sourced session, keeping the two paths from
  fighting over the same session.

### 3. Capability handshake via the `features` array

`GET /api/v1/capabilities` gains a top-level `features` array (alongside the existing
per-engine capability tables). New feature identifiers:

- `sessions.apply` — the daemon accepts `PUT`/`DELETE /api/v1/sessions/{name}`.
- `session.attach` — the daemon serves the attach WebSocket (ADR 0045).
- `quota.v2` — the daemon serves the unified provider quota snapshot (ADR 0046).

The operator checks `features` before using a capability, so one operator image works
against older daemons: a daemon without `sessions.apply` falls back to the existing
ConfigMap + pod-roll path with no operator changes visible to users.

### 4. Live apply, ConfigMap kept as fallback

The `AgentSession` controller reconciles each session **live**: on a spec change it calls
`PUT` (or `DELETE`) on the orchestrator's daemon instead of editing the supervisor
ConfigMap. No pod roll happens.

The ConfigMap rendering and hash annotation are **kept** as the fallback path for daemons
that do not advertise `sessions.apply` (and as a bootstrap for a fresh orchestrator pod).
Behaviour for such daemons is exactly today's behaviour.

### 5. What still needs a pod roll

Two parts of a session are materialised as pod-level artifacts and therefore still require
an orchestrator pod roll when they change:

- the `spec.repo` clone init step (the repository clone is prepared as an init step with a
  volume), and
- instruction mounts (`spec.instructions` referencing ConfigMap/Secret content mounted into
  the pod).

Everything else — engine, sandbox, grants, supervision options, suspension — applies live
through the daemon API.

## Consequences

- Editing one `AgentSession` no longer restarts sibling sessions on the same orchestrator.
- During the transition there are two sources of session truth (supervisor ConfigMap and
  daemon state store). The `source` field resolves ownership per session; a session is
  either `file`-sourced (ConfigMap path, unchanged behaviour) or `api`-sourced (live path).
- The daemon state store becomes authoritative for session liveness across restarts; the
  controller's status mirroring (polling `GET /api/v1/sessions`) is unchanged in shape, only
  richer in fields (`source`, `config_hash`).
- Old daemons keep working unchanged via the ConfigMap fallback; no flag day.

### Migration of existing sessions

Existing sessions migrate in two steps, performed automatically by the operator on upgrade
for daemons advertising `sessions.apply`:

1. **Remove from the ConfigMap, one roll.** The controller removes the sessions from the
   supervisor ConfigMap and lets the pod roll once. This stops each existing session
   exactly once; after the roll the orchestrator runs with no `file`-sourced sessions.
2. **Re-apply via `PUT`.** The controller re-creates every `AgentSession` through
   `PUT /api/v1/sessions/{name}`. Sessions come back as `api`-sourced, managed live from
   then on.

The one-time cost is a single restart per session during step 1. After migration, every
further change is live and touches only the session that changed.
