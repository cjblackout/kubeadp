# ADR: A2A Mesh Control Plane (kubeadp-agent jobset messaging redesign)

- **Status**: Accepted (decision), phase M0
- **Date**: 2026-12-10
- This ADR records the decision; the normative description of the target design
  lives in `src/kubeadp-agent/SPEC.md` §7 (Jobset Messaging / A2A Mesh), §10.2,
  §5.6.1 and §5.6.2.

## Context

Today, agent-to-agent (A2A) messaging between kubeadp-agent pods is secured by
a **shared root key** with HMAC-derived per-jobset secrets and member proofs:

- Every pod of a peer group mounts the same `jobset_root_key_file`
  (`/etc/kubeadp-agent/jobset-root-key`, from the shared Secret
  `kubeadp-group-<peerGroup>`).
- Each agent holds a credential file (§6.5 of the SPEC) listing
  `{agent_id, jobsets: [{jobset_id, epoch, secret, member_proof}]}`; proofs are
  statelessly derived and verified from the root key.
- Membership is **creator-authorised**: a session (or operator) that starts a
  job presents a creator proof; a per-jobset row is created on the hosting pod.
- Discovery is by Kubernetes Service label `a2a.kubeadp/agent=true` plus a
  static `A2A_PEERS` registry; `GET /a2a/agents` lists the agents of a jobset
  hosted by a pod.
- The API bearer is a **per-agent token** (each Agent has its own Secret
  `<agent>-kubeadp`, one API token), created once by the controller and never
  rotated by it: rotating a token is deleting the Secret, which the controller
  recreates with a fresh token.
- Session job control ("team" stopgap): an orchestrator session that needs to
  act as a team member is granted the shared API token file
  (`grants.team` / `KUBEADP_API_TOKEN_FILE`).

### Problems with the status quo

1. **One shared secret, no per-principal identity.** Every agent of a peer
   group shares one root key and one API token. A compromise of any pod leaks a
   credential that authenticates as the whole group; there is no way to revoke
   one principal without churning the whole group.
2. **Creator-authorised membership is forgeable by design at the pod level.**
   Any pod holding the root key can derive the creator proof of a jobset it
   hosts and add members it "started". Membership rests on the shared secret,
   not on a real authorization decision.
3. **No actor-level policy.** There is no declarative statement of who may talk
   to whom or perform which action; authorization is binary "shares a jobset"
   plus hard-coded special cases (the operator's `interrupt` escalation, the
   `grants.team` stopgap).
4. **No offline revocation.** Bumping an epoch invalidates every earlier
   credential, but there is no per-principal revocation and no upper bound on
   how long a revoked (or merely expired) token keeps working at peers.
5. **Discovery trusts the data plane.** Pods discover each other directly from
   Services; the directory is not authoritative and there is no single place to
   audit "who is known".
6. **Broad blast radius.** The shared API bearer also guards `/api/v1`; a
   leaked group token escalates to full control-plane control of every member.

### Objectives

- **Kubernetes-native identity**: the cluster ServiceAccount system (already
  the attestation root) issues per-principal identity; no external PKI/SPIRE,
  no operator-owned signing keys in the cluster (kept only for optional future
  federation).
- **Control plane / data plane split**: the **operator** is the control plane —
  identity authority, directory, policy decision point (PDP), jobset registry
  and audit sink. The **daemons** (worker/orchestrator pods) are data-plane
  policy enforcement points (PEPs) that verify offline and never touch the
  Kubernetes API.
- **Per-principal identity**: an Agent, a session and a mesh job each get their
  own identity; WHO comes from the presented token, WHAT from an
  operator-pushed policy bundle.
- **Declarative policy**: an A2APolicy CRD (CEL) governs messages and job
  control; default deny.
- **Real revocation**: deleting a session or job kills its token online (bound
  Secret); a bundle revocation epoch bounds the offline window.
- **Direct cutover** in one release (no long-lived legacy mode), with the
  migration phased behind M1…M8.

## Decision

Adopt the **pure Kubernetes ServiceAccount model** for the A2A mesh control
plane:

- **One ServiceAccount per principal.**
  - Each **Agent** gets its own ServiceAccount (the Agent's own SA).
  - Each **session** on an orchestrator Agent gets a per-session SA
    `kubeadp-session-<name>` plus a per-session **Secret as the TokenRequest
    bound object** (deleting the session deletes the bound Secret and thus the
    token for online verifiers).
  - Each **mesh job** (a job started into a jobset under the mesh) gets a
    per-job SA, created **lazily** only when the owning Agent has the mesh
    enabled, and **removed by the Job TTL** (bounded object churn).
  - Tokens are issued by Kubernetes `TokenRequest` with audience
    `kubeadp-mesh` (projected token volumes mount the SA token; the same
    projected volume also carries audience `kubeadp-server` for the control
    API). `expirationSeconds` minimum 600 (Kubernetes minimum); the daemon
    renews via the operator's renew endpoint **roughly every 5 minutes**.
- **WHO from the token, WHAT from the bundle.**
  - No `jti`, `scope` or `jobset` claims in the token: the token identifies the
    principal by its SA subject
    (`system:serviceaccount:<namespace>:<serviceaccount>`).
  - Memberships, capabilities and per-successor facts come from the
    **operator-pushed policy bundle**, keyed by the SA subject, delivered over
    the per-Agent API token channel (the agent's own API token, not a shared
    group token).
- **Verification.**
  - Online path: the operator runs a Kubernetes `TokenReview` for tokens it
    validates itself.
  - Offline path (data plane): each daemon verifies tokens against the
    **mirrored cluster SA issuer key set** shipped inside the policy bundle —
    no network call, no Kubernetes API access from the daemon.
  - **No** operator Ed25519 signing key, **no** JWKS endpoint of our own, **no**
    `/a2a/v1/credentials/*` minting (a `credentials` endpoint is replaced by a
    **renew** endpoint that only calls Kubernetes `TokenRequest`).
- **Revocation.**
  - Online window: deleting the session/job deletes its bound Secret → the
    token stops verifying at the operator and at any online verifier.
  - Offline window: the operator bumps a **bundle revocation epoch** and pushes
    it; a daemon refuses bundles/principals beyond `maxStale` (default 15
    minutes) — the worst-case residual is bounded by the token lifetime
    (10 minutes) shortened by the push.
- **Signed cards / bundle signatures are NOT required in-cluster**: bundles
  travel over the authenticated per-Agent channel. The operator key (if ever
  configured) is reserved for future federation across clusters.
- **Membership**: the operator is the jobset registry. A daemon learns
  membership from the pushed bundle. Jobset **join at start** is authorised by
  the operator: the starter daemon calls
  `POST /a2a/v1/jobsets/{id}/members` with the starter's own token; the
  operator verifies `sub == creator` and that policy allows `jobs:start` on
  the target worker, adds the member and **pushes the bundle delta
  synchronously before the new principal's first message** (fail closed on
  timeout). The **creator proof is removed**; a member cannot add members on
  its own.
- **End / revoke**: `DELETE` or `status.ended` bumps the epoch and puts the
  member on the **revocation list in bundles**; messages of an ended jobset
  expire. Peers no longer propagate `:end` directly to each other.
- **Daemon tables become caches**: `jobset` / `jobset_member` on the daemon are
  caches of the operator registry; **no secret or proof is persisted** on the
  daemon.
- **Policy**: A2APolicy CRD (namespaced, CEL `when`, actions, effects),
  evaluated by the data plane against the bundle; **deny wins, no allow =
  deny**; default limits of §7.6 remain, overridable per rule via `rateLimit`.
  `interrupt` becomes a policy action instead of the hard-coded operator
  exception.
- **Discovery**: the operator **directory** (REST + watch) replaces Service
  label discovery and per-pod `GET /a2a/agents`.

Design decisions that shaped this: the change ships in the **next release**;
the earlier "operator-minted JWT bearer" design is **superseded** by the pure
ServiceAccount model; the operator is the **only** identity authority (no
SPIRE); migration is a **direct cutover**, not a long-lived Legacy mode.

## Alternatives considered

### A. Status quo: shared root key + HMAC derivations (rejected for the target)

Kept during development (M0 keeps documenting both: the shipped behaviour in
§13.3, the target in §7), but not the target. Shortcomings are in Context above
(shared secret, forgeable creator authority, no policy, no per-principal
revocation, no authoritative directory). It also makes "team" boundaries real
only at the peer-group granularity; every member can impersonate the group.

### B. Operator-minted JWT bearer (superseded)

The first design had the operator mint JWTs for agents/sessions/jobs (its own
Ed25519 key pair, a `/a2a/v1/credentials/*` minting endpoint, `jti`/`scope`/
`jobset` claims, delegated object binding). It was **superseded by the pure
ServiceAccount model** because:

- Kubernetes already issues short-lived, audience-scoped tokens with bound
  object support; minting our own adds a second PKI and a second issuer to
  audit, with no benefit over `TokenRequest`.
- The cluster SA issuer key set is already the trust anchor; mirroring it
  (rather than minting under our own key) keeps the cluster as the single
  attestation root and lets TokenReview be the online verifier.
- The bound-object revocation available via Secret deletion is exactly the
  session/job lifecycle we already manage, for free.

### C. SPIFFE / SPIRE (rejected)

Full SPIFFE/SPIRE gives workload attestation and mTLS SVIDs, but adds a whole
new control plane (SPIRE server, agents, registration entries) and a second
identity source to reconcile with Kubernetes. Our identities already exist as
ServiceAccounts; `sub` from a projected token is the SVID equivalent. SPIRE
does not remove the need for the operator directory and policy bundle. The
SPIFFE ID **format** (`spiffe://<trust-domain>/ns/<ns>/agent/<agent>[...]`) is
adopted for identifiers, not SPIFFE the machinery. An mTLS SVID layer remains a
possible future hardening, not a dependency of this design.

### D. mTLS between pods as the primary control (rejected as primary)

Mutual TLS + Cilium/Mesh AuthorizationPolicies is complementary (see §10.5)
but not the identity layer: it does not express agent-level principals (a pod
is a principal only), it does not give per-message authorization, and it cannot
express jobset membership or policy actions such as `interrupt`. The mesh
keeps network policies as a defense-in-depth layer.

## Consequences

### Positive

- **Per-principal identity and audit**: every message and every job-control
  call is vouched by a unique SA subject; a compromise of one pod no longer
  impersonates the group.
- **Real revocation**: session/job deletion kills the token online (bound
  Secret) and the bundle revocation epoch bounds the offline window; revocation
  is immediate, not "rotate the whole group".
- **Declarative policy**: A2APolicy (CEL) replaces hard-coded exceptions
  (operator `interrupt`, `grants.team`) with data; default deny, deny wins.
- **Control/data split**: daemons verify offline; they lose the Kubernetes API
  dependency for discovery and can be firewalled from `kubernetes.default.svc`.
- **No operator secret material in the cluster** beyond the existing per-Agent
  API tokens; the shared group Secret's root key and group API token are
  retired.
- The SPIFFE ID *format* gives portable, human-readable principal names
  without vendoring SPIFFE.

### Negative / trade-offs

- **TokenRequest object churn**: one TokenRequest per live mesh session/job
  every ~5 minutes, plus per-job SA created/removed with the job. Object churn
  is bounded by the Job TTL and by `renew` reusing the existing SA. The
  apiserver **audit log records every TokenRequest** — operators must expect
  this volume.
- **`expirationSeconds` minimum is 600 s** (10 minutes), so a token can stay
  valid up to ~10-15 minutes after revocation for a daemon that never sees the
  push; the renewal cadence (5 minutes) and the 15-minute `maxStale` bound keep
  the residual bounded and measurable.
- **Operator RBAC breadth**: the operator needs
  `serviceaccounts`/`serviceaccounts/token` create/delete and `secrets`
  create/delete in the Agent namespaces, scoped by a per-namespace Role — a
  broad token-minting privilege that must be locked down (see RBAC in the chart
  and the threat model).
- **One more moving part**: the bundle push pipeline (issuer-key mirroring,
  revocation epoch, deltas) is new control-plane machinery; M1/M2/M3 carry it.
- **Mixed-version pods cannot exchange**: during the migration a mesh daemon
  and a legacy daemon have no common credential (legacy = HMAC headers, mesh =
  bearer SA token). The cutover is a flag day.
- **Directory replaces label discovery**: pods no longer discover each other
  directly; the operator directory must be highly available for *bootstrap*,
  even though steady-state messaging is offline. Bundle staleness is the new
  availability risk (mitigated by fail-closed `maxStale`).

### Migration / cutover plan

Phased build-out (each phase is independently shippable; the cutover is the
flag day in M8):

- **M0 (this change): documentation only.** Rewrite SPEC §7, §10.2, §5.6.1,
  §5.6.2 to describe the target mesh design; add this ADR with the threat
  model and cutover plan; mark unverified statements. No code changes.
- **M1 — identity:** SA controllers (per-Agent SA; per-session SA
  `kubeadp-session-<name>` + bound Secret; lazy per-job SA removed by Job TTL),
  projected token volumes (audience `kubeadp-mesh` + `kubeadp-server`),
  TokenRequest renew endpoint (~5 min, bound object), cluster SA issuer key
  mirroring into the bundle, bundle revocation epoch.
  - Operator-side M1 implementation: leader-elected Ed25519 signing keyset
    with key IDs and overlap rotation stored in `kubeadp-a2a-signing-keys`,
    `GET /api/v1/a2a/jwks.json`, and
    `POST /api/v1/namespaces/{namespace}/a2a/credentials` (TokenReview with
    audience `kubeadp-mesh`, ServiceAccount-only principal in `{namespace}`
    belonging to an existing Agent/AgentSession/Job, bounded audience/TTL).
- **M2 — directory:** operator directory REST + watch resolver; remove
  Service-label discovery and the daemon's Kubernetes client.
  - Operator-side M2 implementation: `GET /api/v1/a2a/v1/directory` (index
    over Agents, AgentSessions and Jobs behind the authenticated+authorized
    `/api/v1` group; `?watch=1` SSE change stream; RouteAuthzTable rule
    `agents list`). The controller injects `KUBEADP_A2A_OPERATOR_URL` and a
    projected mesh token volume (audiences `kubeadp-mesh` + `kubeadp-server`,
    env `KUBEADP_A2A_SA_TOKEN_FILE`) into agent and job pods. The daemon's
    `mcp-a2a` client resolves peers from the directory and no longer talks to
    the Kubernetes API; `A2A_PEERS` remains the no-operator bootstrap/fallback.
    Message authentication between daemons is unchanged (jobset HMAC headers)
    until the M8 bearer cutover.
- **M3 — policy:** A2APolicy CRD, CEL evaluation, policy bundles, data-plane
  PEP fail-closed `maxStale` (default 15 min), `interrupt` as a policy action.
- **M4 — jobset registry:** Jobset CRD; operator-managed membership; join at
  start authorisation (`POST /a2a/v1/jobsets/{id}/members`, bundle delta pushed
  synchronously, fail closed on timeout); end/revoke push; daemon `jobset` /
  `jobset_member` become caches; drop creator/member proofs.
- **M5 — audit (shipped):** the daemons batch their local metadata-only
  `a2a_audit` rows (SPEC §7.15: from/to, message id, size, channel, outcome,
  timestamps — never message text) to the operator audit sink
  (`POST /api/v1/a2a/v1/audit`), authenticated with the daemon's kubeadp-mesh
  ServiceAccount token; the operator derives the sender from the token (never
  the body), bounds body size, row count, per-sender rate and keeps a bounded
  in-memory ring. Denials (rejected rows and streamed PEP refusals) surface as
  Kubernetes Events (`A2ADenied` / `A2ARevoked`) on the sender Agent and in the
  metrics `kubeadp_a2a_messages_total{from_team,to_team,result,reason}`,
  `kubeadp_a2a_denied_total` and `kubeadp_a2a_bundle_age_seconds` (bounded label
  values, served on the operator `/metrics`). Users read the ring at
  `GET /api/v1/a2a/v1/audit` with RBAC (`agents/a2a/audit` `get`, scoped to the
  namespaces the caller may read; a mesh caller sees its own namespace's rows).
  The hash-chained issuance log is dropped (owner decision, see
  [Alternative B](#b-operator-minted-jwt-bearer-superseded)). Daemon side the streamer
  (`core::a2a::stream`) replays on failure and never blocks delivery.
- **M6 — control plane tokens:** per-Agent API tokens (already the direction),
  retire the shared group Secret, session job control by mesh token, remove
  `grants.team`.
- **M7 — UX:** dashboard A2A page, `kubeadp-cli a2a`, RBAC, chart roles, docs.
- **M8 — cutover (flag day):** remove the root key / HMAC derivation, Service
  label discovery, `A2A_NAMESPACES`, the daemon Kubernetes client, and the
  legacy paths. A non-`a2a.mesh` daemon gets `Agent.status.conditions`
  `A2AReady=False` reason `DaemonTooOld`, and the operator refuses that
  daemon's A2A surface. Upgrade notes in docs.

**Cutover order (operator first):** deploy the new operator → deploy the new
agent image → roll the Agents (Deployments) → sessions and mesh jobs restart.
A mixed-version pair cannot exchange (no shared credential), so the release is
atomic; the `DaemonTooOld` guard makes the failure mode explicit rather than a
silent auth failure.

**Removed artifacts**: `jobset_root_key_file` (deprecated, ignored in Mesh),
HMAC derivations, creator/member proofs, Service-label discovery,
`A2A_NAMESPACES`, the daemon Kubernetes client, `grants.team`, the shared group
Secret's `jobset-root-key` and shared `api-token` contents.

## Threat model: compromised pod — before vs after

Assumed attacker: an adversary with code execution inside one worker or
orchestrator pod (e.g. via a prompt-injection-supplied script that escapes the
sandbox, a supply-chain compromise of an installed package, or a misconfigured
agent). The pod's OS-level credentials (ServiceAccount token of the pod's own
SA, files in its volumes) are in scope; the network is otherwise protected by
CiliumNetworkPolicies (§10.5).

### Before (shared root key + shared group API token)

- **Group impersonation**: the pod holds the group root key and the group API
  token. It can derive secrets and member proofs for *any* jobset in the group,
  fabricate creator proofs, and read/modify the group's jobsets — it can talk
  as any member and to any member. There is no per-principal boundary.
- **Full control-plane escalation**: with the group API token it calls
  `/api/v1` on every member pod (start jobs, kill, GC, remote-control, read the
  audit of every job the group can see). A single pod compromise is a group and
  control-plane compromise.
- **No targeted revocation**: revoking the group means rotating the shared
  root key and API token for every member and every running session/job —
  effectively a full redeploy. CVE-style containment is slow.
- **Discovery pivot**: the pod lists labelled Services and (with a readable SA
  token) calls the Kubernetes API to discover targets; if the pod SA also has
  broad RBAC, discovery extends cluster-wide.

### After (per-principal SA tokens, operator control plane)

- **Single-principal blast radius**: the pod holds its own SA token (audience
  `kubeadp-mesh`) and the operator-pushed bundle. The bundle tells it only what
  it is a member of and what the policy allows it to do; the token authenticates
  as *one* principal, not the group.
- **No silent privilege on creation**: it may **ask** the operator to join a
  jobset at start, but the operator checks `sub == creator` and the policy
  (`jobs:start` on the target worker) — a compromised pod cannot add itself or
  others to jobsets it is not authorised for, cannot fabricate creator proofs
  (none exist), and cannot impersonate another principal (the token's `sub` is
  the identity, and the bundle is keyed by subject).
- **Control plane protected**: the API bearer is the Agent's own token
  (`kubeadp-server` audience), not a group token; a single pod compromise no
  longer yields group-wide control-plane access. RBAC is per-Agent.
- **Targeted revocation**: delete the session (bound Secret) → token dead for
  online verifiers; bundle revocation epoch closes the offline window within
  `maxStale` (default 15 min). Containment is per-principal and minutes, not a
  group rotation.
- **Discovery confined**: discovery goes through the operator directory over
  the authenticated channel; the daemon has no Kubernetes API access, so the
  pod cannot pivot to cluster enumeration with its own credentials.
- **Remaining residual risks (accepted, mitigated)**:
  - A one-time caches-drop of the whole bundle (compromise the operator or its
    per-Agent channel) would let the attacker impersonate up to the delegated
    principals until the next bundle revision / revocation; the audit stream
    (M5) makes this detectable. The per-Agent channel is locked down (M6) and
    the operator is itself a minimised pod.
  - A pod holding a valid bundle can keep *reading* what it may already read
    for up to `maxStale` after revocation; bounded and measurable.
  - TokenRequest minting privilege on the operator SA is a new, high-value
    target; the per-namespace Role and audit-log monitoring are the mitigations
    (the issuance log was dropped, see M5).

## References

- Prior art considered (see also SPEC history): Kagenti (Red Hat) — operator
  creates per-agent AgentCard CRs bound to SPIFFE workload identity, JWS-signed
  cards, mTLS + AuthorizationPolicy delegation; ANS (OWASP/GoDaddy, IETF
  draft-narajala-courtney-ansv2) — version-bound identity, discovery/trust
  split, transparency log; AGNTCY (Cisco/LF) — ADS OCI+DHT, identity badges,
  SLIM (draft-mp-agntcy-ads-01); agentgateway (Solo.io/LF AAIF) — data-plane
  proxy with JWT/mTLS/RBAC/CEL external auth; Google A2A/GKE — card
  `securitySchemes` + JWS, SPIFFE binding.
- Normative target: `src/kubeadp-agent/SPEC.md` §7, §10.2, §5.6.1, §5.6.2.
- Shipped behaviour (as implemented today): `src/kubeadp-agent/SPEC.md` §13.3
  and `src/kubeadp-agent/DOCS.md`.
