# ADR: Team CR and Config-Driven Feature Model (KA-87)

## Status
Accepted (2026-12-02)

## Context
Previously, agent collaboration used `Agent.spec.peerGroup` (an optional string) and a shared Secret `kubeadp-group-<group>` with HMAC-derived jobset secrets. Projects existed as a CRD (`Project`) without dedicated dashboard pages. The dashboard and CLI rendered controls unconditionally and explained configuration errors after the fact.

## Decision
1. **Team CR (`teams.kubeadp.io/v1alpha1`, short name `tm`)**:
   - Every `Agent` belongs to a `Team` in its namespace via `spec.teamRef.name`. There is no admission/CEL rejection for omitting `teamRef`: the controller guarantees the invariant by idempotently assigning any `Agent` without `spec.teamRef` (and none from its `AgentTemplate`) to its `spec.peerGroup` Team or the namespace's `default` Team (creating the `Team` if missing).
   - `Team.spec` holds `displayName`, `description`, `a2a` (`enabled` default true, `maxMessageBytes`, `rateLimit`), `defaults` (`templateRef`, `projects[]`, `engine`, `sandbox`, `maxConcurrentJobs`, `quota`), and `suspend`.
   - `Team.status` holds `members[]` (`agent`, `role`, `ready`, `suspended`, `activeJobs`, `sessions`), `orchestrators` count, `conditions` (`Ready`, `MembersReady`, `A2AReady`, `QuotaOK`), and `observedGeneration`.
   - A Team without an orchestrator is valid (workers only).
   - Deletion of a Team with members is blocked by a finalizer (`kubeadp.io/team-members`) and a server-side deletion guard.
   - One-shot migration on upgrade: creates one `Team` per distinct `peerGroup` (and a `default` Team for Agents without one), sets `teamRef` on every Agent, and ignores `peerGroup` thereafter (to be removed one release later).
2. **Project CR Pages**:
   - Full dashboard CRUD (list, create, edit form + YAML, delete blocked while referenced with referencing Agents/Teams list, default-project switch, usage panel).
   - Agent and Team forms select Projects via `MultiSelect`.
3. **Config-Driven Dashboard and CLI (`internal/features`)**:
   - Single source of truth in Go (`internal/features`) computing effective features from `KubeadpConfig`, `Team`, `Agent` (role, engine, `/api/v1/capabilities`, persistence, standby, ttyd, preview ports, repo-sync, quota, suspend, readiness), object state (`Job`, `AgentSession`, `Project`), and caller RBAC (`SelfSubjectRulesReview`).
   - Exposed via `GET /api/v1/features?namespace=&kind=&name=` and embedded in list/detail responses.
   - Configuration flows edit the owning object and return to the page, validating client-side against CRD OpenAPI schemas served by `GET /api/v1/schemas/{kind}`.
4. **A2A on Team Scope**:
   - Full mesh within a Team (workers included); no A2A across Teams.
   - Policy bundles derived from Team membership; per-Agent/per-session ServiceAccount tokens replace shared Secrets.

## Consequences
- `internal/teams` health reasons (structural validity wins over member readiness) and `GET /api/v1/namespaces/{ns}/teams` remain compatible during migration.
- `tests/stress/known-defects.txt` entries for KA-87 are removed once all phases land.
