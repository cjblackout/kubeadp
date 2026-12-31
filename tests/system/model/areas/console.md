# Console area (KA-181) — points and the cases that prove them

Area **console**: the web console (React, `ui/`). Real behavior is proven in
`tests/system/ui` (Playwright, real cluster, runs as a Job from
`manifests/ui-runner-job.yaml`); looks are proven in `tests/ui` (visual,
fixtures, `tests/ui/src/sections/*.js`). Per the round rules, nothing below
touches product code, charts or docs; only files under `tests/` are changed.

This file maps every point of the console area to the case (and the
assertion) that proves it, or marks it *to be written*. The catalogue is the
list, not this file: `python3 tests/system/catalogue.py --write FILE` dumps
every point and every present case. A point counts only when a case that
passes on the test cluster proves it by its effect.

## Kinds in this area (from `catalogue.py points()`)

| Kind | Count | Proven by |
|------|-------|-----------|
| `console pages` | 41 | one walk / per-page checks, mechanism `b`+`c` |
| `control of the console x device` | 1118 | console walk, mechanism `b` |
| `page x device x theme` | 164 | console walk, mechanism `b` |
| `page x role` | 164 | console walk, mechanism `b` |
| `field set in the console` | 1152 | form-table driver, mechanism `a` |
| scenario `page of the console` (14 lines x device x theme) | 56 | page-agnostic checks, mechanism `c` + walk |
| scenario `object` with `way=console` (7 lines x 10 kinds) | 70 | form-table driver, mechanism `a` |

The four counted kinds are not yet in `coverage.py` `KINDS`; cov-harness is
adding them. The calls (`ctx.prove`, `ctx.scenario`) that record a console
point are agreed with cov-harness and are used verbatim once confirmed; until
then every row below states the case + the assertion, which is the substance a
proving call must carry.

## Sources of truth

A console assertion proves a point only against an independent source, not
against what the page happens to draw:

- **Form save / read-back**: the object read back through the Kubernetes API
  (`kubectl get` / REST) must equal every field of the table that was filled
  in; reopening the form must show the same values; changing one field must
  change only that field in the object.
- **The captured request**: a create/update POST body is compared field by
  field to the typed literals, on top of the cluster read-back.
- **Effect of a control** (walk, `b`): the effect is one of *a request was
  sent, an object changed, a dialog opened, the address changed*; the walk
  records which one and checks it, and reports every control nobody reached.
- **Page checks** (`c`) and scenario lines assert visual/accessibility/state
  outcomes, compared to the documented words of `website/docs`.

Expectations come from `SPEC.md`, `src/kubeadp-agent/SPEC.md` and
`website/docs`, never from current code behavior. A case that fails because of
a real defect is a good case and the defect is reported with `file:line`; a
case is never weakened, skipped or repeated to make it green.

## Proving mechanism `a` — one form test driven by a table per kind

One driver, parameterised by a table with rows *(field, control, value, path
in the object)*. For each object kind (`Agent`, `AgentTemplate`, `Job`,
`CronJob`, `AgentSession`, `Project`, `Team`, `A2APolicy`, `Role`,
`KubeadpConfig`) it:

1. fills in every section, saves, and asserts the object read by the
   Kubernetes API equals the table (each `path in the object` is checked);
2. opens the form again and asserts it shows the saved values;
3. changes each field in turn and asserts that only that field of the object
   changed;
4. for refused values, asserts the exact validation message and that no
   create/update POST was sent (posts counter via `page.route`).

Refused-input rows (wrong value, missing required, half of a paired rule) are
proven the same way they are now in `31-agent-forms.spec.js` (exact message +
no POST). This proves the `field set in the console` kind (each CRD field
reaches the cluster through the console) and the `object way=console`
scenario lines.

Status: **to be written** as the per-kind table driver. The present
`31-agent-forms.spec.js` proves the pattern for `Agent` (valid create filled
field-by-field, captured POST == typed literals == REST read-back; refused
values show exact message and no POST). The same driver is to be extended to
the other nine kinds and to the edit path (change one field, only that field
changes).

## Proving mechanism `b` — walk over every page per role, device, theme

One walk per page exercises every control the page shows, records it by file
and position exactly as `catalogue.py` names it (`ui/src/<file> <Type>#<n>`),
checks its effect (request sent / object changed / dialog opened / address
changed), and reports every control nobody reached by name. The walk runs for
each role (`nobody`, `viewer`, `operator`, `admin`), device (`desktop`,
`phone`) and theme (`light`, `dark`) — this proves `control of the console x
device`, `page x device x theme` and `page x role`. Controls a role must not
see at all are proven by the *rights* scenario "sees no button in the console
for what it may not do" and recorded by the same walk.

Whole suite must stay below 60 minutes, so the walk is one program over the
page/role/device/theme table (a sweep), not thousands of hand-written tests.

**Control-to-source binding (design, written down first; product code stays
as it is):** `catalogue.py` names a control by `file Type#n`, the *n*-th
occurrence of that tag in the `ui/src` source. Because we may not add test
attributes to product code, the walk binds runtime elements to catalogue
identities with a **static locator table**, one per page file
(`tests/system/ui/lib/control-table/<file>.js`), mapping `Type#n` to a stable
CSS/ARIA locator authored by reading the `tsx`. The walk iterates catalogue
order, resolves the locator, and records the element actually found; any
`Type#n` whose locator is missing or matches nothing (or is *reached by nobody*
because the page never renders it) is reported by name. The locator tables are
**to be written**, one per page, when the cases are written.

## Proving mechanism `c` — page-agnostic checks (all pages)

These one-per-page checks hold on every page and on every run (both runtimes,
default and gVisor); a failure names the page and the check:

- no text is cut, overlaps or leaves its box; no sideways scroll;
- each of the states *loading, empty, refused, failed* is said in the page's
  own words;
- every table sorts, filters, clears and pages, and keeps it on return;
- every form opens with the present values and sends only changes;
- every form shows the server error at the field;
- every deletion asks, names the object and can be cancelled;
- every address opens directly, after a reload and with the back key;
- usable with the keyboard alone; has names for a screen reader;
- follows a change made by kubectl without a reload;
- lost connection is shown and ends by itself;
- a session that ends returns to the sign-in and then to the page;
- times shown in the viewer's zone and in full words;
- no error in the browser log (already enforced by the strict hygiene in
  `pagebase.js`).

These are the `page of the console` scenario lines. Present partial coverage:
the strict-hygiene `pagebase.js` (console/page errors, `http>=400`, visited
route markers), `38-errors.spec.js`, `39-frame.spec.js`, `52-logs.spec.js`,
`45-*.spec.js` (unknown route), and theme handling. The remaining lines
(cut text, sideways scroll per theme/device, keyboard-only, screen-reader
names, state words per page, kubectl-follow, lost-connection, viewer-zone
times) are **to be written** as a shared per-page checklist run by the walk.

## Console pages — present proving spec(s) or *to be written*

The 41 dashboard routes (`dashboard_pages` + sidebar, deduped; the present
page list below). "Present" means the spec navigates the page and asserts on
it; most detail/create/edit pages are exercised by the page objects in
`tests/system/ui/pages/` and the form driver; where no present case clearly
proves the page it is marked *to be written* and is covered by the walk.

| Page | Present proving spec(s) | Effect assertion |
|------|-------------------------|------------------|
| `/` (dashboard) | `39-frame`, `44-day-dashboard`-like specs | page renders, key metrics; walk `b`+`c` **to be written** |
| `/agents` | `30-agents`, `46-agents-list` | list, table sort/filter/paging; empty/refused states |
| `/agents/:ns/:name` | `43-terminals` (agent detail) | detail renders; **assert content** to be written |
| `/agents/:ns/:name/edit` | `47-agent-edit` | change one field -> only that field changes |
| `/agents/create` | `31-agent-forms`, `32-projects-teams` | full form-table driver `a` |
| `/jobs` | `35-access`, `51-job-detail` | list, sort/filter/paging, empty/refused |
| `/jobs/:ns/:name` | `51-job-detail` | detail (status/log/files); **content asserts to be written** |
| `/jobs/create` | `35-access`, `65-job-create` | form driver `a` (Job) |
| `/cronjobs` | `39-frame`, `49-cron-detail` | list; sort/filter **to be written** |
| `/cronjobs/:ns/:name` | `49-cron-detail` | detail; **asserts to be written** |
| `/cronjobs/:ns/:name/edit` | — | **to be written** (edit one field) |
| `/cronjobs/create` | — | **to be written** (form driver `a`, CronJob) |
| `/sessions` | `47-sessions`, `59-sessions-list` | list, sort/filter, terminal open |
| `/sessions/:ns/:name` | `59-sessions-list` | detail/terminal; **asserts to be written** |
| `/sessions/:ns/:name/edit` | `60-session-edit` | change one field -> only that field |
| `/sessions/create` | — | **to be written** (form driver `a`, AgentSession) |
| `/projects` | `53-projects`, `46-agents-list` | list, sort/filter, attach |
| `/projects/:ns/:name` | `68-project-detail` | detail; **asserts to be written** |
| `/projects/:ns/:name/edit` | `54-project-edit` | edit one field |
| `/projects/create` | `32-projects-teams`, `67-project-create` | form driver `a` (Project) |
| `/roles` | `55-roles`, `35-access` | list, RBAC visibility per role |
| `/roles/:ns/:name` | `70-role-detail` | detail |
| `/roles/:ns/:name/edit` | `56-role-edit` | edit one field |
| `/roles/cluster/:name` | `71-cluster-role-detail` | detail |
| `/roles/cluster/:name/edit` | `57-cluster-role-edit` | edit one field |
| `/roles/create` | — | **to be written** (form driver `a`, Role) |
| `/s/:token` | `58-share-link`, `43-session-day` | share link opens session |
| `/service-accounts` | `35-access`, `48-service-accounts` | list/crud |
| `/config` | `48-config` | chart/user config form; change one field |
| `/logs` | `52-logs`, `33-agent-life` | log view, scroll |
| `/messaging` | `66-messaging` | send/message list |
| `/a2a` | — | **to be written** (A2A policy page + policy form) |
| `/teams` | `61-teams-list`, `32-projects-teams` | list |
| `/teams/:ns/:group` | — | **to be written** (detail) |
| `/teams/:ns/:group/edit` | `62-team-edit` | edit one field |
| `/teams/create` | `32-projects-teams` | form driver `a` (Team) |
| `/templates` | `63-templates-list`, `34-templates` | list |
| `/templates/:ns/:name` | — | **to be written** (detail) |
| `/templates/:ns/:name/edit` | `64-template-edit` | edit one field |
| `/templates/create` | `32-projects-teams`, `34-templates` | form driver `a` (AgentTemplate) |

Notes: page→spec is derived by grepping the specs for the routes they
navigate; the mapping is approximate and a page that a spec merely mentions is
still **to be written**. The edit-detail pages share the "change one field,
check only that field changed" assertion of mechanism `a`.

## Open list — what the present test cluster cannot prove, and what it needs

- **`/a2a`, `/roles/create`, `/sessions/create`, `/cronjobs/create`, and the
  detail pages** have no present case that clearly proves them; they need the
  form-table driver (mechanism `a`) extended to `A2APolicy`, `Role`,
  `AgentSession`, `CronJob` and the per-kind edit path.
- **Every page x device x theme and page x role combination** needs the walk
  (mechanism `b`) over the page/role/device/theme table; the control-to-source
  locator tables do not exist yet.
- **The `page of the console` lines** (cut text, sideways scroll, keyboard
  only, screen-reader names, per-state words, kubectl-follow, lost connection,
  viewer-zone times) need the shared per-page checklist (mechanism `c`), most of
  which is **to be written**.
- The four counted console kinds are not yet tracked by `coverage.py`; the
  proving calls (`ctx.prove` / `ctx.scenario`) for them come from cov-harness
  and the rows here state the case + assertion they must carry.

The 41-page walk and the per-kind form driver keep the whole suite below 60
minutes (one program over tables, one agent reused per file, both runtimes);
every generated case runs alone by its id and cleans up after itself, also
after a failure.
