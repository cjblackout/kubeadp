# Run model and the workflow journeys

This directory holds the data the coverage gate derives its four figures
from:

- `dimensions.py` — the settings of one run (agent, its template, the
  project, the job or session) with their values read from the CRD
  schemas at run time or from the code (file:line); the pairs of values
  the product refuses, each with the rule that refuses it.
- `transitions.py` — states and transitions of job, session, agent and
  cron job, taken from phase/condition constants in the code; for every
  action and state either the allowed result or the refusal message
  (`ALLOWED`, `REFUSED`).

The gate (`tests/system/coverage.py`) shows four figures: surfaces,
pairs of values, transitions, pairs of transitions. The runner records
them from what passing runs really did: the settings of the objects a
case created (merged into one run view by `record.py`) and the states it
observed on them.

## The contract of the tables

`contract.py` says how an area supplies rows, probes, drivers, observers,
invariants and scenario functions; `rows/<area>.py` holds them, and
`rows/examples.py` shows one of each. The program makes and runs the cases:
no area writes its own runner. `python3 tests/system/runner/test_contract.py`
checks that every row fits the catalogue and has a probe. A probe reads the
effect in the product, never the field that was just written.

## The area files

`areas/<area>.md` maps one area's points (from `tests/system/catalogue.py`)
to the case that proves each: present journeys first, then the open items
with their planned case and assertion, then the quirks and defects the
mapping found. Written per area as the workflow work starts; the first are
`areas/sessions.md` and `areas/platform.md`.

## The workflow journeys (proposal, not yet written)

The journeys below are the target form of the stress test: one case is
one workflow of a real user from beginning to end, and the surfaces,
value pairs and transitions are proven inside it. Refusals stay small
table-driven cases (J16 already covers every CRD rule). Old cases are
moved area by area, at most 40 per portion; a case is deleted only in
the commit that adds its proven replacement (ledger: `MOVED.md`).

1. **W1 First day (team, project, agent, job).** Create team, project
   with a private repository, agent (one per engine), start a job from a
   prompt, follow status/result/log/events/files, read the diff, commit,
   review, clean up. Settings: engine (x3), hosts, template vs own,
   repository named + private, caller REST and kubectl. Replaces the
   hand-written `jobs`/`rest` warm-up cases and the e2e AgentTemplate
   and Agent Deployment cases.
2. **W2 Corrections loop.** interrupt, message, retry with prompt, pause
   and resume during a long turn, compact, fork of a retried job,
   revert/unrevert, discard, delete in every state; every action also in
   the states that refuse it. Proves the job action-by-state table and
   the followable transition pairs. Replaces the `jobs` action cases.
3. **W3 Capacity day.** One agent with maxConcurrentJobs 1 and one with
   several, the queue fills, suspend with queued jobs, resume, standby
   idle suspend and auto-resume on a new job. Proves jobs-per-agent,
   suspend, standby and the queue transitions. Replaces the capacity
   and standby cases.
4. **W4 Scheduled work.** CronJob with Allow/Forbid/Replace against a
   running child, missed schedule with startingDeadlineSeconds, the
   retention limit, suspend, resume, manual trigger. Replaces the
   `cronjobs` area.
5. **W5 Quota day.** Start-rate quota in Strict/Warn/Audit, provider
   quota against a 429ing model, quota-override, refresh on demand.
   Replaces the `quota` cases.
6. **W6 Repositories and contexts.** Project with a private and a public
   repository, job with a named repository and several inline contexts,
   repo-sync keeps the checkout current. Replaces the repository and
   context cases.
7. **W7 A day in sessions.** Interactive session per engine, message,
   files, stop/restart, crash and supervisor restart, share link with
   allowlist, expiry and revoke, remote control on and off,
   configuration change with and without a pod roll. Replaces the
   session, terminal and share cases.
8. **W8 Who may do what.** none/viewer/operator/admin, one-namespace and
   custom-rule roles over REST, CLI and console; the refusals (401/403)
   per route. Replaces the `rest` authz and `security` access cases.
9. **W9 Persistence and rough handling.** Persistence deletion policies
   Delete/Retain/Orphan, worker restart, controller kill, agent pod
   kill, a lost job that converges. Replaces the `resilience` cases.
10. **W10 Tools and memory.** mcpServers, skills, plugins, project
    instructions, custom compaction, hindsight on and off. Replaces the
    `features` cases.
11. **W11 The busy working day (load).** Agents of all engines at their
    job maximum, several sessions, queues full, cron jobs firing,
    agent-to-agent messages, open log streams and terminals, large
    logs/diffs; during it controller, server and an agent pod are
    killed, the model answers slowly, wrongly and with 429, and the API
    server is unreachable for a time. Ends: nothing lost, duplicated or
    stuck, queues empty, no container restarts, no resource growth, the
    API within fixed response times. Length and size are options with a
    sensible default. Replaces the `parity` load cases and extends J11.
12. **W12 CRD refusals (done, J16).** Every CRD rule with a valid and an
    invalid value against the API server, plus defaults and
    immutability; generated at run time from the CRD files. Replaces
    the 183 `crds` cases.
13. **W13 Teams and A2A.** Team with members, A2A policy, message
    between agents, member move, deletion refusals while in use.
    Replaces the `surfaces` A2A and team cases.
14. **W14 Console walkthrough.** The same day as W1-W5 through the
    dashboard: pages, forms, terminals, themes, empty and error states.
    Replaces the dashboard (ui-a) and console (ui-b) suites.
15. **W15 Install and upgrade.** Helm install, upgrade, chart values and
    CRD rollout on a live system. Replaces the chart/Helm lifecycle
    cases.

Order of work: W1-W3 first (they carry the largest pair and
transition share), then W4-W10, W13, W15; W8/W14 need the console
adapter of the unified frame; W11 last.
