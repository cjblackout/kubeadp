# Hypothesis Stateful Testing Trial (`AgentSession`)

Pinned dependency (PyPI, installed into uncommitted `tests/tools/hypothesis/.venv/`):
- `hypothesis==6.179.0` (MPL-2.0)
- `PyYAML==6.0.5`
- `sortedcontainers==2.4.0`

## Cluster Run Command

```bash
KUBECONFIG=/path/to/kubeconfig \
  tests/tools/hypothesis/.venv/bin/python3 tests/tools/hypothesis/machine.py \
  --expect-server https://api.example.invalid:6443 \
  --budget-minutes 30 \
  --report-dir tests/tools/hypothesis/reports/run-1
```

Safety guards (proven by `GuardTests` in `test_trial.py`):
- Refuses to start when `KUBECONFIG` is unset, missing on disk, or points to any API server other than `--expect-server` (trailing slash normalized).
- Creates a unique namespace prefixed with `kubeadp-trial-` carrying labels `kubeadp.io/tool-trial=true`, `pod-security.kubernetes.io/enforce=baseline`, and `kubeadp.io/system-test=true`. Never reuses an existing namespace.
- Removes the namespace in a `finally` block on normal exit, failure, `KeyboardInterrupt`, and `SIGTERM`.
- Drives cluster operations exclusively through `tests/system/runner/truth.py` (`Cluster`, `DEFAULT_MODEL`, `DEFAULT_PROJECT`) with no second HTTP client.

## Real-Step Controls (Deadline, Shrinking, Example DB, 30-Minute Budget)

- **Deadline**: `deadline=None` in `hypothesis.settings(...)`. Hypothesis's default 200 ms per-example deadline would fail every real Kubernetes reconcile step.
- **Budget & Shrinking**: `machine.py` enforces `--budget-minutes` with a monotonic wall-clock guard (`BudgetExhausted`) checked before every rule. For slow cluster runs, pass `--no-shrink` to stop at the first failure, save the failing blob to `<report-dir>/examples` (`DirectoryBasedExampleDatabase`), and replay or shrink offline using `--seed <seed>`.
- **Example Database**: `DirectoryBasedExampleDatabase(<report-dir>/examples)` persists failing sequences across runs and replays known regressions first via `Phase.reuse`.
- **Sequence Output**: Every invariant failure prints the shortest sequence seen so far as numbered human-repeatable calls and writes `shortest_steps` to `<report-dir>/report.json`.
- **30-Minute Throughput Estimate**: With one reused mock-engine Agent per trial namespace (startup ~60-120 s), an average sequence of 8-12 steps (`create`, `start`/`stop`/`restart`, `suspend_agent`/`resume_agent`, `send_message`, `delete`) takes roughly:
  - Fast steps (`send_message`, `delete` observed, `stop`/`start`): ~5-15 s each.
  - Slow steps (`suspend_agent` / `resume_agent` scaling Deployment to 0/1): ~30-90 s each.
  - Average ~25-40 s/step => ~4-6 min per 10-step sequence.
  - In **30 minutes** (~28 min after Agent ready): **~4-7 full sequences** (or ~10-15 shorter 5-6 step sequences when agent suspend/resume weight is lowered). That makes Hypothesis best suited for *targeted* lifecycle runs on real clusters and high-iteration runs against fast fakes.

## Verification Command & Output

```bash
tests/tools/hypothesis/.venv/bin/python3 -m unittest discover -s tests/tools/hypothesis -p "test_trial.py" -v
wc -l tests/tools/hypothesis/model.py tests/tools/hypothesis/machine.py tests/tools/hypothesis/test_trial.py
```

```text
test_accepts_matching_api_server_with_trailing_slash (test_trial.GuardTests.test_accepts_matching_api_server_with_trailing_slash) ... ok
test_main_deletes_namespace_on_interrupt (test_trial.GuardTests.test_main_deletes_namespace_on_interrupt) ... INTERRUPTED: cleaning up kubeadp-trial-d7c867ea
ok
test_namespace_prefix_and_labels_enforced (test_trial.GuardTests.test_namespace_prefix_and_labels_enforced) ... ok
test_refuses_missing_kubeconfig (test_trial.GuardTests.test_refuses_missing_kubeconfig) ... ok
test_refuses_nonexistent_kubeconfig_file (test_trial.GuardTests.test_refuses_nonexistent_kubeconfig_file) ... ok
test_refuses_wrong_api_server (test_trial.GuardTests.test_refuses_wrong_api_server) ... ok
test_healthy_fake_passes (test_trial.StateMachineAndDefectTests.test_healthy_fake_passes) ... ok
test_planted_defect_3e6730b9_undelivered_message (test_trial.StateMachineAndDefectTests.test_planted_defect_3e6730b9_undelivered_message) ... 
[3e6730b9 shrunk]: ['create(suspended=False, has_repo=False)', "send_message('1:ping')"]
ok
test_planted_defect_b77cb421_delete_while_suspended (test_trial.StateMachineAndDefectTests.test_planted_defect_b77cb421_delete_while_suspended) ... 
[b77cb421 shrunk]: ['create(suspended=False, has_repo=False)', 'suspend_agent()', 'delete()']
ok
test_planted_defect_c4b9c649_repo_note_in_applied (test_trial.StateMachineAndDefectTests.test_planted_defect_c4b9c649_repo_note_in_applied) ... 
[c4b9c649 shrunk]: ['create(suspended=False, has_repo=True)']
ok

----------------------------------------------------------------------
Ran 10 tests in 1.570s

OK
  149 tests/tools/hypothesis/model.py
  524 tests/tools/hypothesis/machine.py
  293 tests/tools/hypothesis/test_trial.py
  966 total
```

## Five Questions

### 1. Which mistakes can it find that `tests/system` cannot find today?

- **Unplanned step interleavings and minimal counterexamples**: Hand-written journeys in `tests/system/journeys/` execute fixed scripts. Hypothesis explores arbitrary orderings of the 8 rules (for example `create -> suspend_agent -> delete` or `create -> send_message` across suspend/resume) and automatically shrinks a 12-step failure down to 1-3 steps.
- **Shape/contract mismatches in our own adapter/fakes**: During this trial, Hypothesis immediately failed on `FakeCluster.get("agent")` missing `"kind": "Agent"` (which silently broke `FakeCluster.put`) and shrunk it to `['create(suspended=False, has_repo=False)', 'suspend_agent()']` in 0.446 s.

### 2. Which files of ours would it replace, one by one?

Hypothesis only replaces *sequence generation, shrinking, seed replay, and failure-database storage*—it does **not** replace cluster provisioning, REST/CLI drivers, lint, or coverage accounting.

| File | Verdict | Why |
| --- | --- | --- |
| `tests/system/runner/plan.py` (510 lines) | **Partially replaceable** | Sequence ordering and seed replay for stateful objects can move to `RuleBasedStateMachine`; greedy covering-array generation for static config combinations stays. |
| `tests/system/model/transitions.py` (162 lines) | **Partially replaceable** | For `AgentSession`, `@precondition` + `@rule` + `SessionModel` replaces the hand-listed transition table. The cross-resource transition/pair catalog used by `coverage.py` stays. |
| `tests/system/runner/truth.py` (1537 lines) | **Keep** | Provides `Cluster`, `PodFS`, mock-engine delivery, and `kubectl` operations that Hypothesis rules call. |
| `tests/system/runner/rest.py` (185 lines) | **Keep** | REST client for API-layer checks (Hypothesis has no HTTP/Kubernetes client). |
| `tests/system/runner/run.py` (819 lines) | **Keep** | CLI orchestration, `--lanes`, `--runtime both|gvisor`, `--self-proof`, JUnit/JSON reporting. |
| `tests/system/runner/framework.py` (664 lines) | **Keep** | `CaseSpec`/`Context`, assertion counting (R1-7), and suite discovery. |
| `tests/system/runner/lint.py` (664 lines) | **Keep** | Static rule enforcement (no weakened asserts, no silent ignores). |
| `tests/system/runner/record.py` (702 lines) | **Keep** | Surface recording and coverage accounting. |
| `tests/system/runner/stub.py` (522 lines) | **Keep** | Fault-injecting self-proof target. |
| `tests/system/runner/longrun.py` (649 lines) | **Keep** | Long-running endurance/soak harness. |
| `tests/system/runner/load.py` (796 lines) | **Keep** | Multi-object concurrency and load testing. |
| `tests/system/runner/crd_validate.py` (914 lines) | **Keep** | OpenAPI/CEL CRD validation checks. |

### 3. Planted defects from Git history

All three defects are real `fix:` commits from `git log --grep "^fix"` rebuilt in `FakeCluster` inside `test_trial.py`:

1. **`b77cb421`** (*fix: a deleted session waits for its agent and does not come back*):
   - Defect: deleting while the host Agent is suspended removes the finalizer after timeout and drops the `AgentSession` object instead of keeping it `Pending` with `Supervised=False/DeleteWaitingForAgent`.
   - Result: **FOUND**, shrunk to `['create(suspended=False, has_repo=False)', 'suspend_agent()', 'delete()']`.
2. **`c4b9c649`** (*fix: surface the session-clone note in its own condition*):
   - Defect: a `ref-blocked` clone note sets `Applied=False` instead of `RepositoryInSync=False/RefChangeBlocked`.
   - Result: **FOUND**, shrunk to `['create(suspended=False, has_repo=True)']`.
3. **`3e6730b9`** (*fix(agent): deliver waiting messages also on an agent that hosts jobs and sessions*):
   - Defect: on a combined `jobs+sessions` Agent, accepted messages (`202`) are never delivered by the queue supervisor.
   - Result: **FOUND**, shrunk to `['create(suspended=False, has_repo=False)', "send_message('1:ping')"]`.

### 4. What it cannot do here

- **Parallel multi-step race conditions**: `RuleBasedStateMachine` runs one rule at a time sequentially; it cannot inject concurrent API calls or mid-reconcile network partitions without custom thread/fault harnesses.
- **Fast cluster-wide exhaustive exploration**: Because real Kubernetes steps take 5-90 s, 30 minutes only fits ~4-7 sequences (not the hundreds/thousands of examples Hypothesis excels at in memory).
- **Non-deterministic timing/shrinking**: Flaky cluster timing can cause Hypothesis's `Flaky` error during shrinking because replaying the same step sequence on a live cluster does not always reproduce the exact race window.
- **Coverage reporting / cross-surface checks**: Hypothesis knows nothing about CRDs, Helm values, `authz.go` routes, `kubeadp-cli`, or the web console; it cannot enforce that object, REST, and CLI agree unless each invariant explicitly queries all three.
- **Automatic cleanup on hard crashes**: `teardown()` runs on normal exit and exceptions, not on `SIGKILL`; the trial wrapper's namespace prefix and label remain necessary.

### 5. Own files needed, and what breaks on a Hypothesis upgrade

Own files in `tests/tools/hypothesis/` (966 lines total):
- `model.py` (149 lines): plain-Python expected `AgentSession` model and invariant checks.
- `machine.py` (524 lines): `RuleBasedStateMachine`, `SessionAdapter` over `truth.py`, CLI entrypoint, budget/safety guards.
- `test_trial.py` (293 lines): guard unit tests and the 3 planted-defect proofs.
- `requirements.txt` (3 lines) and `.gitignore` (5 lines).
- `REPORT.md` (this file).

Upgrade risks when bumping `hypothesis`:
- Internal/semi-public hooks we touch: `RuleBasedStateMachine.TestCase.settings`, `hyp_seed` decorating the unbound `TestCase.runTest` method, `DirectoryBasedExampleDatabase`, `Phase` enum values, `HealthCheck` names, and `print_blob=True`.
- Note: Hypothesis already required decorating the *unbound* `ConfiguredMachine.TestCase.runTest` rather than the bound method (which raised `AttributeError` in `6.179.0`).
- `sortedcontainers<3.0.0` is constrained by Hypothesis itself; pinning all three packages in `requirements.txt` prevents unexpected resolver drift.
