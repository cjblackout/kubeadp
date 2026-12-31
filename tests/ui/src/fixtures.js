// Deterministic API fixtures and Playwright route interceptor for tests/ui.
// Allows the dashboard Playwright suite to run against the built UI alone
// without a live Kubernetes cluster.
//
// The dashboard reads flat API objects with named array keys (see
// ui/src/api/client.ts): list responses are `{ jobs: [...] }`,
// `{ agents: [...] }`, `{ teams: [...] }`, `{ projects: [...] }`, etc. and the
// individual objects are the flat server responses (top-level name/namespace,
// not nested metadata/spec/status). The fixtures below mirror those shapes.

// Reading one agent or template also returns its stored spec.
function withSpec(item) {
  const { role, engine, profile, workspaceDir, teamRef, projects, worker } = item;
  return { ...item, spec: { role, engine, profile, workspaceDir, teamRef, projects, worker, ...item.spec } };
}

// Provider quota (QuotaV2) snapshot whose windows have already been reset.
// Served for GET /agents/{name}/quota and POST /agents/{name}/quota/refresh,
// so the dashboard must mark it stale instead of showing it as a current limit.
const STALE_QUOTA = {
  enforcement: 'Warn',
  snapshots: [
    {
      engine: 'opencode',
      account_key: 'default',
      provider: 'anthropic',
      source: 'native',
      via: 'probe',
      fetched_at: '2026-12-20T08:00:00Z',
      stale: true,
      windows: [
        { name: 'five_hour', used_percent: 92, remaining_percent: 8, resets_at: '2026-12-19T06:00:00Z', stale: true },
        { name: 'weekly', used_percent: 41, remaining_percent: 59, resets_at: '2026-12-17T00:00:00Z', stale: true },
      ],
    },
  ],
  decision: { mode: 'Warn', allowed: true, would_deny: false, can_use_percent: 100, stale: true },
  status: null,
};

// The raw Kubernetes object behind a RoleItem: the server puts it in
// RoleItem.object and the role detail page renders it in its raw view.
function roleObject(kind, name, namespace, rules, extra = {}, labels = { 'kubeadp.io/role': 'true' }) {
  return {
    apiVersion: 'rbac.authorization.k8s.io/v1',
    kind,
    metadata: { name, ...(namespace ? { namespace } : {}), ...(labels ? { labels } : {}) },
    ...extra,
    rules,
  };
}

function createFixtures() {
  const now = '2026-12-10T15:00:00Z';

  const agents = [
    {
      name: 'worker-opencode',
      namespace: 'kubeadp-stress',
      hosts: ['jobs', 'sessions'],
      engine: 'opencode',
      profile: 'general',
      workspaceDir: '/workspace',
      maxConcurrentJobs: 2,
      credentialsCount: 0,
      pluginsCount: 0,
      projects: [{ name: 'default' }, { name: 'web-app' }],
      createdAt: now,
      conditions: [
        { type: 'Ready', status: 'True', reason: 'Available', message: 'Agent deployment is ready', lastTransitionTime: now },
        { type: 'WorkerReachable', status: 'True', reason: 'Reachable', message: 'Worker API responded in 12ms', lastTransitionTime: now },
        { type: 'InstructionsLoaded', status: 'True', reason: 'Loaded', message: 'Loaded global instructions', lastTransitionTime: now },
        { type: 'MountsVisible', status: 'True', reason: 'Visible', message: 'All configured mounts are visible in the sandbox', lastTransitionTime: now },
      ],
      serverStatus: { ready: true, suspended: false, url: 'http://worker-opencode.kubeadp-stress:4096', port: 4096 },
      workerStatus: {
        ready: true,
        lastSyncTime: now,
        capacity: { maxParallel: 2, running: 1 },
        disk: { totalBytes: 107374182400, freeBytes: 53687091200 },
        models: ['claude-sonnet-4-20250514', 'gpt-4o'],
        projects: [
          { name: 'default', branch: 'main', head: 'abc1234', jobs: 0 },
          { name: 'web-app', branch: 'feat/ui', head: 'def5678', jobs: 1 },
        ],
      },
      quotaStatus: { provider: 'anthropic', remainingPercent: 85, resetsAt: '2026-12-10T16:00:00Z' },
    },
    {
      name: 'worker-claude',
      namespace: 'kubeadp-stress',
      hosts: ['jobs'],
      engine: 'claude-code',
      profile: 'general',
      workspaceDir: '/workspace',
      maxConcurrentJobs: 1,
      credentialsCount: 0,
      pluginsCount: 0,
      createdAt: now,
      conditions: [
        { type: 'Ready', status: 'True', reason: 'Available', message: 'Ready', lastTransitionTime: now },
        { type: 'WorkerReachable', status: 'True', reason: 'Reachable', message: 'Worker API responded in 9ms', lastTransitionTime: now },
      ],
      serverStatus: { ready: true, suspended: false, url: 'http://worker-claude.kubeadp-stress:4096', port: 4096 },
      workerStatus: {
        ready: true,
        lastSyncTime: now,
        capacity: { maxParallel: 1, running: 0 },
        disk: { totalBytes: 107374182400, freeBytes: 80530636800 },
        models: ['claude-sonnet-4-20250514'],
        projects: [{ name: 'default', branch: 'main', head: 'abc1234', jobs: 0 }],
      },
    },
    {
      name: 'orch-antigravity',
      namespace: 'kubeadp-stress',
      hosts: ['sessions'],
      engine: 'antigravity',
      teamRef: { name: 'core-team' },
      profile: 'orchestrator',
      workspaceDir: '/workspace',
      maxConcurrentJobs: 2,
      credentialsCount: 1,
      pluginsCount: 0,
      // A single attached project, so the session form's project picker
      // preselects it (mirrors how workers expose their attached projects).
      projects: [{ name: 'web-app' }],
      createdAt: now,
      conditions: [
        { type: 'Ready', status: 'True', reason: 'Available', message: 'Orchestrator ready', lastTransitionTime: now },
        { type: 'WorkerReachable', status: 'True', reason: 'Reachable', message: 'Worker API responded in 11ms', lastTransitionTime: now },
      ],
      serverStatus: { ready: true, suspended: false, url: 'http://orch-antigravity.kubeadp-stress:4096', port: 4096 },
      orchestratorStatus: { deploymentReady: true, repoSyncReady: true, services: ['a2a', 'preview'], pvcs: [] },
      workerStatus: {
        ready: true,
        lastSyncTime: now,
        capacity: { maxParallel: 2, running: 0 },
        disk: { totalBytes: 107374182400, freeBytes: 73400320000 },
        models: ['gemini-2.5-pro'],
        projects: [{ name: 'default', branch: 'main', head: 'abc1234', jobs: 0 }],
      },
    },
    // One ready worker per engine, so the engine-parity matrix can open a real
    // detail page for each engine and assert its display name in the header.
    {
      name: 'stress-worker-opencode',
      namespace: 'kubeadp-stress',
      hosts: ['jobs'],
      engine: 'opencode',
      profile: 'general',
      workspaceDir: '/workspace',
      maxConcurrentJobs: 2,
      credentialsCount: 0,
      pluginsCount: 0,
      createdAt: now,
      conditions: [
        { type: 'Ready', status: 'True', reason: 'Available', message: 'Ready', lastTransitionTime: now },
        { type: 'WorkerReachable', status: 'True', reason: 'Reachable', message: 'Worker API responded in 10ms', lastTransitionTime: now },
      ],
      serverStatus: { ready: true, suspended: false, url: 'http://stress-worker-opencode.kubeadp-stress:4096', port: 4096 },
      workerStatus: {
        ready: true,
        lastSyncTime: now,
        capacity: { maxParallel: 2, running: 0 },
        disk: { totalBytes: 107374182400, freeBytes: 53687091200 },
        models: ['claude-sonnet-4-20250514'],
        projects: [{ name: 'default', branch: 'main', head: 'abc1234', jobs: 0 }],
      },
    },
    {
      name: 'stress-worker-claude-code',
      namespace: 'kubeadp-stress',
      hosts: ['jobs'],
      engine: 'claude-code',
      profile: 'general',
      workspaceDir: '/workspace',
      maxConcurrentJobs: 2,
      credentialsCount: 0,
      pluginsCount: 0,
      createdAt: now,
      conditions: [
        { type: 'Ready', status: 'True', reason: 'Available', message: 'Ready', lastTransitionTime: now },
        { type: 'WorkerReachable', status: 'True', reason: 'Reachable', message: 'Worker API responded in 9ms', lastTransitionTime: now },
      ],
      serverStatus: { ready: true, suspended: false, url: 'http://stress-worker-claude-code.kubeadp-stress:4096', port: 4096 },
      workerStatus: {
        ready: true,
        lastSyncTime: now,
        capacity: { maxParallel: 2, running: 0 },
        disk: { totalBytes: 107374182400, freeBytes: 64424509440 },
        models: ['claude-sonnet-4-20250514'],
        projects: [{ name: 'default', branch: 'main', head: 'abc1234', jobs: 0 }],
      },
    },
    {
      name: 'stress-worker-antigravity',
      namespace: 'kubeadp-stress',
      hosts: ['jobs'],
      engine: 'antigravity',
      profile: 'general',
      workspaceDir: '/workspace',
      maxConcurrentJobs: 2,
      credentialsCount: 0,
      pluginsCount: 0,
      createdAt: now,
      conditions: [
        { type: 'Ready', status: 'True', reason: 'Available', message: 'Ready', lastTransitionTime: now },
        { type: 'WorkerReachable', status: 'True', reason: 'Reachable', message: 'Worker API responded in 11ms', lastTransitionTime: now },
      ],
      serverStatus: { ready: true, suspended: false, url: 'http://stress-worker-antigravity.kubeadp-stress:4096', port: 4096 },
      workerStatus: {
        ready: true,
        lastSyncTime: now,
        capacity: { maxParallel: 2, running: 0 },
        disk: { totalBytes: 107374182400, freeBytes: 73400320000 },
        models: ['gemini-2.5-pro'],
        projects: [{ name: 'default', branch: 'main', head: 'abc1234', jobs: 0 }],
      },
    },
  ];

  const jobs = [
    {
      name: 'job-running-01',
      namespace: 'kubeadp-stress',
      phase: 'Running',
      displayName: 'Dashboard tests',
      agentRef: { name: 'worker-opencode' },
      project: 'web-app',
      description: 'Add unit tests for the dashboard header component.',
      jobId: 'wrk-job-101',
      startTime: now,
      createdAt: now,
      worker: { status: 'running', engine: 'opencode', model: 'claude-sonnet-4-20250514', branch: 'main', worktree: '/workspace/project-a' },
      effective: {
        grantsOrigin: 'project',
        grants: { roPaths: ['/opt/tools'] },
        credentials: [{ name: 'gh', origin: 'agent' }],
        contexts: [{ name: 'app', origin: 'project' }],
        skills: [{ name: 'team', origin: 'job' }],
        mcpServers: [{ name: 'fs', origin: 'config' }],
      },
      conditions: [{ type: 'Running', status: 'True', reason: 'JobRunning', message: 'Job is executing', lastTransitionTime: now }],
    },
    {
      name: 'job-completed-02',
      namespace: 'kubeadp-stress',
      phase: 'Completed',
      agentRef: { name: 'worker-claude' },
      project: 'default',
      description: 'Audit API route authorization rules.',
      jobId: 'wrk-job-102',
      startTime: now,
      completionTime: now,
      createdAt: now,
      worker: {
        status: 'done',
        engine: 'claude-code',
        model: 'claude-sonnet-4-20250514',
        branch: 'main',
        commit: 'abc1234',
        result: '# Audit complete\n\nThe authorization route table is in order and every endpoint has a matching rule.\n\n- 42 routes checked\n- 0 routes without a rule\n',
      },
      transcript: [
        { plane: 'data', kind: 'assistant', level: 'info', job_id: 'j2', step: 'c1/0', text: 'Inspecting the repository ' },
        { plane: 'data', kind: 'assistant', level: 'info', job_id: 'j2', step: 'c1/0', text: 'and its API route table now.' },
        { plane: 'data', kind: 'tool_call', level: 'info', job_id: 'j2', step: 'c1/1', tool: 'read_file', input: { path: 'internal/server/authz.go' }, text: '' },
        { plane: 'data', kind: 'tool_result', level: 'info', job_id: 'j2', step: 'c1/1', tool: 'read_file', text: 'package server' },
        { plane: 'data', kind: 'final', level: 'info', job_id: 'j2', text: 'All routes are covered.' },
      ],
      conditions: [{ type: 'Completed', status: 'True', reason: 'JobSucceeded', message: 'Completed successfully', lastTransitionTime: now }],
    },
    {
      name: 'job-lost-03',
      namespace: 'kubeadp-stress',
      phase: 'Failed',
      agentRef: { name: 'worker-opencode' },
      project: 'default',
      description: 'Verify lost job handling.',
      jobId: 'wrk-job-103',
      startTime: now,
      createdAt: now,
      worker: { status: 'lost', engine: 'opencode' },
      conditions: [{ type: 'Failed', status: 'True', reason: 'WorkerJobLost', message: 'Worker no longer knows this job', lastTransitionTime: now }],
    },
  ];

  const templates = [
    {
      name: 'tpl-default',
      namespace: 'default',
      hosts: ['jobs'],
      engine: 'opencode',
      workspaceDir: '/workspace',
      maxConcurrentJobs: 2,
      credentialsCount: 0,
      pluginsCount: 0,
      agentCount: 0,
      createdAt: now,
    },
  ];

  // Cron jobs live in the stress namespace, like the agents the job template
  // references. The top-level spec mirrors the real cronJobToResponse: the full
  // CronJobSpec, with the job spec nested under jobTemplate.spec.
  const cronjobs = [
    {
      name: 'nightly-audit',
      namespace: 'kubeadp-stress',
      schedule: '0 2 * * *',
      concurrencyPolicy: 'Forbid',
      maxRetainedJobs: 10,
      suspend: false,
      active: 0,
      lastScheduleTime: now,
      totalExecutions: 12,
      jobTemplate: {
        description: 'Run nightly audit',
        agentRef: { name: 'worker-opencode' },
        project: 'web-app',
        spec: { description: 'Run nightly audit', agentRef: { name: 'worker-opencode' }, project: 'web-app', model: 'mock/mock-model' },
      },
      spec: {
        schedule: '0 2 * * *',
        concurrencyPolicy: 'Forbid',
        maxRetainedJobs: 10,
        jobTemplate: { spec: { description: 'Run nightly audit', agentRef: { name: 'worker-opencode' }, project: 'web-app', model: 'mock/mock-model' } },
      },
      generation: 3,
      createdAt: now,
    },
  ];

  const sessions = [
    {
      name: 'session-orch-01',
      namespace: 'kubeadp-stress',
      agentName: 'orch-antigravity',
      displayName: 'Release retro',
      engine: 'antigravity',
      phase: 'Running',
      uptimeSecs: 3600,
      restartCount: 0,
      paused: false,
      controlled: true,
      engineReady: true,
      remoteControl: {
        state: 'On',
        name: 'rc-name',
        url: 'https://remote-control.example/sessions/session-orch-01/rc',
      },
      createdAt: now,
      project: 'web-app',
      spec: {
        agentRef: 'orch-antigravity',
        repoURL: 'https://github.com/example/workspace.git',
        remoteControl: true,
      },
    },
  ];

  // Projects and teams live in the stress namespace (ctx.ns of the suites), the
  // same way the production dashboard suite runs against kubeadp-stress.
  // The server counts these from the jobs and sessions it lists.
  for (const agent of agents) {
    agent.runningJobs = jobs.filter((j) => j.agentRef?.name === agent.name && j.phase === 'Running').length;
    agent.sessionsCount = sessions.filter((s) => s.agentName === agent.name).length;
  }

  const projects = [
    {
      name: 'default',
      namespace: 'kubeadp-stress',
      displayName: 'Default Workspace',
      description: 'Shared workspace project',
      repos: [{ name: 'workspace', url: 'https://github.com/example/workspace.git', defaultBranch: 'main' }],
      agents: ['worker-opencode'],
      valid: true,
    },
    {
      name: 'web-app',
      namespace: 'kubeadp-stress',
      displayName: 'Web App',
      description: 'Web application project',
      repos: [{ name: 'web-app', url: 'https://github.com/example/web-app.git', defaultBranch: 'main' }],
      agents: ['orch-antigravity', 'worker-opencode'],
      valid: true,
    },
  ];

  const teams = [
    {
      group: 'core-team',
      namespace: 'kubeadp-stress',
      secretName: 'kubeadp-group-core-team',
      valid: true,
      members: [
        {
          name: 'orch-antigravity',
          hosts: ['sessions'],
          engine: 'antigravity',
          ready: true,
          suspended: false,
          activeJobs: 0,
          sessions: [
            { name: 'session-orch-01', phase: 'Running', engine: 'antigravity', restarts: 0, jobs: [{ name: 'job-running-01', state: 'running' }] },
          ],
        },
        { name: 'worker-opencode', hosts: ['jobs', 'sessions'], engine: 'opencode', ready: true, suspended: false, activeJobs: 1 },
        { name: 'worker-claude', hosts: ['jobs'], engine: 'claude-code', ready: true, suspended: false, activeJobs: 0 },
      ],
      jobs: { running: 1, queued: 0 },
    },
  ];

  const serviceAccounts = [
    { name: 'agent-runner', namespace: 'default', createdAt: now, usedBy: [{ kind: 'Agent', name: 'worker-opencode' }] },
    { name: 'readonly-viewer', namespace: 'default', createdAt: now, usedBy: [] },
  ];

  // rawSpec mirrors the real configToResponse: the CRD spec the settings form
  // seeds from. The flat fields below are the decoded view of the same data.
  const config = {
    name: 'cluster',
    createdAt: now,
    systemImage: { image: 'ghcr.io/example/kubeadp:dev', imagePullPolicy: 'Always' },
    cleanup: { ttlSecondsAfterFinished: 86400, maxRetainedJobs: 50 },
    proxy: null,
    workerDefaults: null,
    jobDefaults: null,
    rawSpec: {
      clusterDomain: 'cluster.local',
      systemImage: { image: 'ghcr.io/example/kubeadp:dev', imagePullPolicy: 'Always' },
      cleanup: { ttlSecondsAfterFinished: 86400, maxRetainedJobs: 50 },
    },
    generation: 7,
  };


  // Control-plane log sources and lines for the /logs page (system logs).
  const systemLogSources = [
    { component: 'controller', pod: 'kubeadp-controller-7d9f8b6c5-abc12', containers: ['controller'], start: '2026-12-20T08:15:00Z', restarts: 0, ready: true },
    { component: 'server', pod: 'kubeadp-server-6b7c8d9e0-def34', containers: ['server'], start: '2026-12-20T08:15:05Z', restarts: 0, ready: true },
    { component: 'tracker-bridge', pod: 'kubeadp-tracker-bridge-5a6b7c8d9-ghi56', containers: ['tracker-bridge'], start: '2026-12-20T08:15:10Z', restarts: 1, ready: true },
  ];
  const systemLogLines = [
    JSON.stringify({ ts: '2026-12-20T08:20:01Z', level: 'info', logger: 'controller.agent', msg: 'Reconciling agent', namespace: 'default', name: 'agent-alpha' }),
    JSON.stringify({ ts: '2026-12-20T08:20:03Z', level: 'info', logger: 'controller.job', msg: 'Job submitted to worker', name: 'job-1', jobId: 'j-42' }),
    JSON.stringify({ ts: '2026-12-20T08:20:07Z', level: 'warn', logger: 'controller.agent', msg: 'Worker sync stale', name: 'agent-beta', age: '12m' }),
    JSON.stringify({ ts: '2026-12-20T08:20:09Z', level: 'error', logger: 'server', msg: 'http request', method: 'GET', path: '/api/v1/jobs', status: 500, bytes: 0, duration: '12ms', requestId: 'r-7' }),
    JSON.stringify({ ts: '2026-12-20T08:20:11Z', level: 'info', logger: 'server', msg: 'http request', path: '/api/v1/system/logs', status: 200, bytes: 214, requestId: 'r-8' }),
    // An event line: the object is the ObjectReference of the object the event
    // is about (regarding), kept by the operator's event recorder.
    JSON.stringify({ ts: '2026-12-20T08:20:13Z', level: 'info', logger: 'events', msg: 'agent updated', type: 'Normal', reason: 'Updated', action: 'Updated', message: 'Agent configuration applied', object: { kind: 'Agent', namespace: 'default', name: 'agent-alpha', uid: '8f14e45f-ceea-4f32-9a1e-5b2f1f4f1e1a' }, related: { kind: 'Agent', namespace: 'default', name: 'agent-alpha', uid: '8f14e45f-ceea-4f32-9a1e-5b2f1f4f1e1a' } }),
  ];

  const cmRules = [{ apiGroups: [''], resources: ['configmaps'], resourceNames: [], verbs: ['get', 'list', 'watch'] }];
  const healthzRules = [{ nonResourceURLs: ['/healthz'] }];
  const viewRules = [
    { apiGroups: [''], resources: ['pods', 'services'], verbs: ['get', 'list', 'watch'] },
    { nonResourceURLs: ['/healthz'] },
  ];
  const roles = [
    { kind: 'Role', name: 'configmap-reader', namespace: 'default', scope: 'namespace', system: false, availableForAccess: true, releasedHere: true, usedBy: [{ kind: 'Job', name: 'job-running-01', namespace: 'default' }], creationTimestamp: now, resourceVersion: '1000', rules: cmRules, object: roleObject('Role', 'configmap-reader', 'default', cmRules) },
    { kind: 'Role', name: 'system:namespaced', namespace: 'default', scope: 'namespace', system: true, availableForAccess: null, releasedHere: false, usedBy: [], creationTimestamp: now, resourceVersion: '1001', rules: healthzRules, object: roleObject('Role', 'system:namespaced', 'default', healthzRules, {}, null) },
  ];
  const clusterRoles = [
    { kind: 'ClusterRole', name: 'view', scope: 'cluster', system: false, availableForAccess: true, releasedHere: false, usedBy: [], creationTimestamp: now, resourceVersion: '2000', rules: viewRules, object: roleObject('ClusterRole', 'view', undefined, viewRules) },
  ];

  return {
    emptyMode: false,
    errorMode: false,
    delayMs: 0,
    info: { version: 'v0.1.0-test', auth: { mode: 'token' }, namespaces: ['default', 'kubeadp-system', 'kubeadp-stress'] },
    namespaces: ['default', 'kubeadp-system', 'kubeadp-stress'],
    config,
    agents,
    jobs,
    templates,
    cronjobs,
    sessions,
    projects,
    teams,
    serviceAccounts,
    roles,
    clusterRoles,
    systemLogSources,
    systemLogLines,
  };
}

// The server's log stream format: every line is an SSE data frame of
// {type:"log",content}, and {type:"done"} marks the end of the tail.
function logSseBody(lines) {
  return (
    lines.map((l) => `data: ${JSON.stringify({ type: 'log', content: l })}\n\n`).join('') +
    `data: ${JSON.stringify({ type: 'done' })}\n\n`
  );
}

async function installMockRoutes(page, state) {
  await page.route('**/*', async (route) => {
    const req = route.request();
    const url = new URL(req.url());
    const p = url.pathname;
    // Collection create endpoints may carry a trailing slash in the request path.
    const pn = p.endsWith('/') ? p.slice(0, -1) : p;

    // Only intercept API and auth endpoints; let static assets pass through.
    if (!p.startsWith('/api/') && !p.startsWith('/auth/')) {
      return route.continue();
    }

    if (state.delayMs > 0) {
      await new Promise((r) => setTimeout(r, state.delayMs));
    }

    const authHeader = req.headers()['authorization'] || '';
    if (authHeader.includes('invalid.garbage.token')) {
      return route.fulfill({
        status: 401,
        contentType: 'application/json',
        body: JSON.stringify({ error: 'Invalid or expired token' }),
      });
    }

    // Auth-gate the API: a request with no bearer token is refused, exactly as
    // the server does, so a first visit lands on the sign-in screen. The
    // no-token probe and the invalid-token submit are exercised against this.
    if (p.startsWith('/api/') && !/^Bearer\s+\S+/.test(authHeader)) {
      return route.fulfill({
        status: 401,
        contentType: 'application/json',
        body: JSON.stringify({ error: 'Unauthorized: a valid token is required' }),
      });
    }

    if (p === '/auth/session') {
      return route.fulfill({
        status: 200,
        contentType: 'application/json',
        body: JSON.stringify({ authenticated: true, user: 'test-user' }),
      });
    }

    if (state.errorMode) {
      return route.fulfill({
        status: 500,
        contentType: 'application/json',
        body: JSON.stringify({ error: 'Simulated server error (500)' }),
      });
    }

    const json = (data, status = 200) =>
      route.fulfill({ status, contentType: 'application/json', body: JSON.stringify(data) });
    const text = (data, status = 200, contentType = 'text/plain') =>
      route.fulfill({ status, contentType, body: data });
    const noContent = () => route.fulfill({ status: 204 });
    const empty = (arr) => (state.emptyMode ? [] : arr);
    const nsMatch = p.match(/^\/api\/v1\/namespaces\/([^/]+)\//);
    const reqNs = nsMatch ? decodeURIComponent(nsMatch[1]) : null;
    const forNs = (arr) => {
      const base = empty(arr);
      if (!reqNs) return base;
      return base.filter((item) => (item.namespace || 'default') === reqNs);
    };
    const FIXED_NOW = '2026-12-10T15:00:00Z';
    const nextId = (prefix) => `${prefix}-${(state._seq = (state._seq || 0) + 1)}`;

    // Mirrors the server's display-name → object-name derivation so the console
    // create forms show a live preview against mocked data. The real rule stays
    // on the server.
    const previewName = (displayName, agentName) => {
      const label = (displayName || '')
        .trim()
        .toLowerCase()
        .replace(/[^a-z0-9-]+/g, '-')
        .replace(/-+/g, '-')
        .replace(/^-+|-+$/g, '');
      if (!label) return '';
      const candidate = `${label}-${agentName}`;
      if (candidate.length <= 63) return candidate;
      return candidate.slice(0, 54) + '-' + candidate.length.toString(16).padStart(8, '0');
    };

    if (p === '/api/v1/info') return json(state.info);
    if (p === '/api/v1/namespaces') return json({ namespaces: state.namespaces });
    const keys = /\/references\/(secrets|configmaps)\/([^/]+)\/keys$/.exec(p);
    if (keys) return json({ kind: keys[1], name: keys[2], items: keys[1] === 'secrets' ? ['password', 'token', 'username'] : ['ca.crt', 'instructions.md'] });
    const reference = /\/references\/([a-z]+)$/.exec(p);
    if (reference) {
      const names = {
        secrets: ['github-token', 'registry-creds'],
        configmaps: ['agent-rules', 'ca-bundle'],
        persistentvolumeclaims: ['datasets'],
        runtimeclasses: ['gvisor'],
        csidrivers: ['csi.example.com'],
        secretstores: ['team-vault'],
        clustersecretstores: ['openbao'],
      };
      return json({ kind: reference[1], items: names[reference[1]] ?? [] });
    }
    if (p === '/api/v1/config') return json(state.config);
    if (/^\/api\/v1\/features/.test(p)) return json({ features: {} });

    // System control-plane logs (Logs page)
    if (p === '/api/v1/system/logs' && req.method() === 'GET') {
      return json({ sources: empty(state.systemLogSources) });
    }
    if (/^\/api\/v1\/system\/logs\/[^/]+$/.test(p) && req.method() === 'GET') {
      const lines = empty(state.systemLogLines);
      // Follow mode streams the same lines the one-shot read returns, so a
      // reconnect (the server replays the tail) is visible and deduplicated.
      if (url.searchParams.get('follow') === 'true') {
        return text(logSseBody(lines), 200, 'text/event-stream');
      }
      return text(lines.join('\n'), 200, 'text/plain');
    }

    const last = p.split('/').filter(Boolean).pop();

    // Roles and Cluster Roles (scoped to kubeadp.io/role=true).
    if (req.method() === 'GET' && pn === '/api/v1/roles') {
      const qNs = url.searchParams.get('namespace');
      const isLabelled = (r) => r.object?.metadata?.labels?.['kubeadp.io/role'] === 'true';
      const nsRoles = state.roles.filter((r) => isLabelled(r) && (!qNs || r.namespace === qNs));
      const crRoles = state.clusterRoles.filter(isLabelled);
      return json({ items: empty([...nsRoles, ...crRoles]) });
    }
    if (req.method() === 'GET' && /^\/api\/v1\/namespaces\/[^/]+\/roles$/.test(p)) {
      return json({ items: forNs(state.roles).filter((r) => r.object?.metadata?.labels?.['kubeadp.io/role'] === 'true') });
    }
    if (req.method() === 'POST' && /^\/api\/v1\/namespaces\/[^/]+\/roles$/.test(pn)) {
      const body = req.postDataJSON() || {};
      const created = { kind: 'Role', name: body.name || nextId('role'), namespace: reqNs || 'default', scope: 'namespace', system: false, availableForAccess: !!body.availableForAccess, releasedHere: true, usedBy: [], creationTimestamp: FIXED_NOW, resourceVersion: nextId('rv'), rules: body.rules || [] };
      created.object = roleObject('Role', created.name, created.namespace, created.rules);
      state.roles.unshift(created);
      return json({ item: created }, 201);
    }
    if (req.method() === 'DELETE' && /^\/api\/v1\/namespaces\/[^/]+\/roles\/[^/]+$/.test(p)) return noContent();
    if (req.method() === 'POST' && /^\/api\/v1\/namespaces\/[^/]+\/roles\/[^/]+\/available$/.test(p)) return json({ available: !!(req.postDataJSON() || {}).available });
    if (/^\/api\/v1\/namespaces\/[^/]+\/roles\/[^/]+$/.test(p) && (req.method() === 'GET' || req.method() === 'PUT')) {
      const found = state.roles.find((r) => r.name === last);
      if (!found) return json({ error: 'Not found' }, 404);
      if (req.method() === 'PUT') found.rules = (req.postDataJSON() || {}).rules || found.rules;
      return req.method() === 'PUT' ? json({ item: found }) : json(found);
    }
    if (p === '/api/v1/clusterroles' && req.method() === 'GET') return json({ items: empty(state.clusterRoles) });
    if (pn === '/api/v1/clusterroles' && req.method() === 'POST') {
      const body = req.postDataJSON() || {};
      const created = { kind: 'ClusterRole', name: body.name || nextId('clusterrole'), scope: 'cluster', system: false, availableForAccess: !!body.availableForAccess, releasedHere: true, usedBy: [], creationTimestamp: FIXED_NOW, resourceVersion: nextId('rv'), rules: body.rules || [] };
      created.object = roleObject('ClusterRole', created.name, undefined, created.rules);
      state.clusterRoles.unshift(created);
      return json({ item: created }, 201);
    }
    if (req.method() === 'DELETE' && /^\/api\/v1\/clusterroles\/[^/]+$/.test(p)) return noContent();
    if (req.method() === 'POST' && /^\/api\/v1\/clusterroles\/[^/]+\/available$/.test(p)) return json({ available: !!(req.postDataJSON() || {}).available });
    if (/^\/api\/v1\/clusterroles\/[^/]+$/.test(p) && (req.method() === 'GET' || req.method() === 'PUT')) {
      const found = state.clusterRoles.find((r) => r.name === last);
      if (!found) return json({ error: 'Not found' }, 404);
      if (req.method() === 'PUT') found.rules = (req.postDataJSON() || {}).rules || found.rules;
      return req.method() === 'PUT' ? json({ item: found }) : json(found);
    }

    if (/\/agents\/[^/]+\/worker\/jobs$/.test(p) && req.method() === 'GET') return json([]);
    if (/\/agents\/[^/]+\/worker\/models$/.test(p)) return json([
      { id: 'mock/mock-model', name: 'Mock Model', provider: 'mock' },
      { id: 'claude-opus-5-5-low', name: 'Claude Opus 5.5 (Low)' },
      { id: 'gemini-helium-low', name: 'Gemini Helium (Low)' },
      { id: 'gpt-5', name: 'GPT-5' },
    ]);

    // Jobs. The fixture mirrors the server: a state filter (comma separated,
    // case-insensitive) narrows the total, and limit/offset page the result
    // with the same 100-item cap the API enforces.
    if (p.endsWith('/jobs') && req.method() === 'GET') {
      let items = forNs(state.jobs);
      const wantedState = url.searchParams.get('state');
      if (wantedState) {
        const wanted = wantedState
          .split(',')
          .map((s) => s.trim().toLowerCase())
          .filter(Boolean);
        items = items.filter((j) => wanted.includes(String(j.phase || '').toLowerCase()));
      }
      const offset = Math.max(0, parseInt(url.searchParams.get('offset') || '0', 10) || 0);
      const limit = Math.min(parseInt(url.searchParams.get('limit') || '20', 10) || 20, 100);
      return json({ jobs: items.slice(offset, offset + limit), total: items.length });
    }
    if (pn.endsWith('/jobs') && req.method() === 'POST') {
      const body = req.postDataJSON() || {};
      const created = {
        name: body.name || nextId('job'),
        namespace: reqNs || 'default',
        phase: 'Pending',
        description: body.prompt || body.description || '',
        agentRef: body.agentRef,
        project: body.project,
        createdAt: FIXED_NOW,
      };
      state.jobs.unshift(created);
      return json(created, 201);
    }
    if (req.method() === 'DELETE' && /\/jobs\/[^/]+$/.test(p)) return noContent();
    if (p.endsWith('/jobs/name-preview') && req.method() === 'POST') {
      const body = req.postDataJSON() || {};
      return json({ name: previewName(body.displayName || '', body.agentName || '') });
    }
    if (/\/jobs\/[^/]+\?/.test(p) && url.searchParams.get('output') === 'yaml') {
      return text(`name: ${last}\nnamespace: default\nphase: Completed\n`);
    }
    if (/\/jobs\/[^/]+\/(job-log|report)$/.test(p)) {
      const [name, resource] = p.split('/').slice(-2);
      const job = state.jobs.find((j) => j.name === decodeURIComponent(name));
      if (resource === 'report') return json({ report: job?.worker?.result ?? '' });
      if (url.searchParams.get('format') === 'json') {
        const read = Number(url.searchParams.get('offset')) > 0;
        return json({ entries: read ? [] : job?.transcript ?? [], next_offset: 1 });
      }
      // Raw logs mirror the worker: an out-of-range offset clamps to the end
      // (so a probe reports the total length) and `limit` caps the returned
      // bytes, letting the dashboard read logs in portions.
      const log =
        (state.jobLogs && state.jobLogs[decodeURIComponent(name)]) ||
        '2026-12-10T15:00:02Z [info] Step 1 completed\n';
      const offset = Math.max(0, parseInt(url.searchParams.get('offset') || '0', 10) || 0);
      const limit = Math.max(0, parseInt(url.searchParams.get('limit') || '0', 10) || 0);
      const start = Math.min(offset, log.length);
      const end = limit > 0 ? Math.min(start + limit, log.length) : log.length;
      return json({ log: log.slice(start, end), next_offset: end, has_more: end < log.length });
    }
    if (/\/jobs\/[^/]+\/logs$/.test(p)) return text('', 200, 'text/event-stream');
    if (/\/jobs\/[^/]+\/diff$/.test(p)) return text('');
    if (/\/jobs\/[^/]+\/files$/.test(p)) return json([]);
    if (/\/agentsessions\/[^/]+\/files$/.test(p)) {
      return json([
        { name: 'README.md', type: 'f', size: 18, mtime: '2026-01-05T10:00:00Z' },
        { name: 'src', type: 'd', size: 4096, mtime: '2026-01-05T10:00:00Z' },
      ]);
    }
    if (/\/agentsessions\/[^/]+\/cat$/.test(p)) return text('# Release retro\n');
    if (/\/agentsessions\/[^/]+\/log$/.test(p)) return text([
      { time: '2026-12-30T09:00:00Z', event: 'started', message: 'session started on engine antigravity', engine: 'antigravity' },
      { time: '2026-12-30T09:05:00Z', event: 'turn_finished', message: 'turn finished', duration_ms: 295000 },
    ].map((e) => JSON.stringify(e)).join('\n') + '\n');
    if (/\/jobs\/[^/]+\/cat$/.test(p)) return text('');
    if (/\/jobs\/[^/]+\/todo$/.test(p)) return json([]);
    if (/\/jobs\/[^/]+\/permissions$/.test(p)) return json([]);
    if (/\/jobs\/[^/]+\/events$/.test(p)) return json([]);
    if (/\/jobs\/[^/]+\/export$/.test(p)) return text('# job export\n');
    if (/\/jobs\/[^/]+$/.test(p) && req.method() === 'GET') {
      const found = state.jobs.find((j) => j.name === last);
      return found ? json(found) : json({ error: 'Not found' }, 404);
    }

    // Agents
    if (p.endsWith('/agents') && req.method() === 'GET') {
      const items = forNs(state.agents);
      return json({ agents: items, total: items.length });
    }
    if (pn.endsWith('/agents') && req.method() === 'POST') {
      const { metadata = {}, spec = {} } = req.postDataJSON() || {};
      const created = {
        ...spec,
        name: metadata.name || nextId('agent'),
        namespace: reqNs || 'default',
        hosts: spec.hosts && spec.hosts.length > 0 ? spec.hosts : ['jobs', 'sessions'],
        engine: spec.engine || 'opencode',
        credentialsCount: 0,
        pluginsCount: 0,
        createdAt: FIXED_NOW,
        serverStatus: { ready: true, suspended: false },
      };
      state.agents.unshift(created);
      return json(created, 201);
    }
    if (req.method() === 'DELETE' && /\/agents\/[^/]+$/.test(p) && !/\/agents\/[^/]+\/(worker|pods|pod)/.test(p)) return noContent();
    if (/\/agents\/[^/]+\/quota$/.test(p) && req.method() === 'GET') {
      return json(STALE_QUOTA);
    }
    if (/\/agents\/[^/]+\/quota\/refresh$/.test(p) && req.method() === 'POST') {
      return json(STALE_QUOTA);
    }
    if (/\/agents\/[^/]+\/worker\/quota(\/refresh)?$/.test(p)) {
      return json({ provider: 'anthropic', remaining: 84, limit: 100, resetAt: '2026-12-10T16:00:00Z' });
    }
    if (/\/agents\/[^/]+\/worker\/projects$/.test(p)) {
      return json([{ name: 'default', branch: 'main', head: 'abc1234', jobs: 0 }]);
    }
    if (/\/agents\/[^/]+\/worker\/auth\/status$/.test(p)) return json({ authenticated: false });
    if (/\/agents\/[^/]+\/worker\/info$/.test(p)) return json({ version: 'v0.1.0-test', ready: true });
    if (/\/agents\/worker-opencode\/pods$/.test(p)) {
      return json({
        pods: [{ name: 'worker-opencode-server-0', phase: 'Running', containers: ['kubeadp-agent'], ready: true, restarts: 0 }],
      });
    }
    if (/\/agents\/worker-opencode\/pods\/[^/]+\/logs$/.test(p)) {
      const lines = [
        { time: '2026-12-20T08:20:10Z', level: 'info', component: 'worker', message: 'listening' },
        { time: '2026-12-20T08:20:10Z', level: 'info', component: 'worker', job: 'wrk-job-101', message: 'job started' },
        { time: '2026-12-20T08:20:11Z', level: 'error', component: 'git', message: 'fetch failed' },
      ];
      const raw = lines.map((l) => JSON.stringify(l));
      // Follow mode streams the same lines the one-shot read returns.
      if (url.searchParams.get('follow') === 'true') {
        return text(logSseBody(raw), 200, 'text/event-stream');
      }
      return text(raw.join('\n'), 200, 'text/plain');
    }
    if (/\/agents\/[^/]+\/pods$/.test(p)) return json({ pods: [] });
    if (req.method() === 'PATCH' && /\/agents\/[^/]+$/.test(p)) {
      const idx = state.agents.findIndex((a) => a.name === last);
      if (idx < 0) return json({ error: 'Not found' }, 404);
      const { spec = {} } = req.postDataJSON() || {};
      state.agents[idx] = { ...state.agents[idx], ...spec };
      return json(withSpec(state.agents[idx]));
    }
    if (/\/agents\/[^/]+$/.test(p) && req.method() === 'GET') {
      const found = state.agents.find((a) => a.name === last);
      return found ? json(withSpec(found)) : json({ error: 'Not found' }, 404);
    }

    // Templates
    if ((p.endsWith('/agenttemplates') || p.endsWith('/templates')) && req.method() === 'GET') {
      const items = forNs(state.templates);
      return json({ templates: items, total: items.length });
    }
    if (/\/(agenttemplates|templates)\/[^/]+$/.test(p) && req.method() === 'GET') {
      const found = state.templates.find((t) => t.name === last);
      return found ? json(withSpec(found)) : json({ error: 'Not found' }, 404);
    }
    if (pn.endsWith('/agenttemplates') && req.method() === 'POST') {
      const { metadata = {}, spec = {} } = req.postDataJSON() || {};
      const created = {
        name: metadata.name || nextId('tpl'),
        namespace: reqNs || 'default',
        hosts: spec.hosts && spec.hosts.length > 0 ? spec.hosts : ['jobs', 'sessions'],
        engine: spec.engine || 'opencode',
        workspaceDir: spec.workspaceDir || '/workspace',
        maxConcurrentJobs: spec.maxConcurrentJobs || 2,
        credentialsCount: 0,
        pluginsCount: 0,
        agentCount: 0,
        createdAt: FIXED_NOW,
      };
      state.templates.unshift(created);
      return json(created, 201);
    }
    if (req.method() === 'DELETE' && /\/(agenttemplates|templates)\/[^/]+$/.test(p)) {
      state.templates = state.templates.filter((t) => t.name !== last);
      return noContent();
    }

    // CronJobs
    if (p.endsWith('/cronjobs') && req.method() === 'GET') {
      const items = forNs(state.cronjobs);
      return json({ cronJobs: items, total: items.length });
    }
    if (/\/cronjobs\/[^/]+$/.test(p) && req.method() === 'GET') {
      const found = state.cronjobs.find((c) => c.name === last);
      return found ? json(found) : json({ error: 'Not found' }, 404);
    }
    if (pn.endsWith('/cronjobs') && req.method() === 'POST') {
      const body = req.postDataJSON() || {};
      const spec = body.spec || {};
      const created = {
        name: body.name || nextId('cron'),
        namespace: reqNs || 'default',
        schedule: spec.schedule || '0 0 * * *',
        concurrencyPolicy: spec.concurrencyPolicy || 'Forbid',
        suspend: !!spec.suspend,
        active: 0,
        lastScheduleTime: FIXED_NOW,
        totalExecutions: 0,
        jobTemplate: spec.jobTemplate || { description: '', agentRef: null },
        createdAt: FIXED_NOW,
      };
      state.cronjobs.unshift(created);
      return json(created, 201);
    }
    if (req.method() === 'DELETE' && /\/cronjobs\/[^/]+$/.test(p)) {
      state.cronjobs = state.cronjobs.filter((c) => c.name !== last);
      return noContent();
    }

    // Agent sessions
    if (p.endsWith('/agentsessions') && req.method() === 'GET') {
      const items = forNs(state.sessions);
      return json({ sessions: items, total: items.length });
    }
    if (pn.endsWith('/agentsessions') && req.method() === 'POST') {
      const body = req.postDataJSON() || {};
      const created = {
        name: body.name || nextId('session'),
        namespace: reqNs || 'default',
        agentName: body.agentName || 'orch-antigravity',
        engine: 'antigravity',
        phase: 'Pending',
        paused: false,
        controlled: true,
        createdAt: FIXED_NOW,
      };
      state.sessions.unshift(created);
      return json(created, 201);
    }
    if (req.method() === 'DELETE' && /\/agentsessions\/[^/]+$/.test(p)) return noContent();
    if (p.endsWith('/agentsessions/name-preview') && req.method() === 'POST') {
      const body = req.postDataJSON() || {};
      return json({ name: previewName(body.displayName || '', body.agentName || '') });
    }
    if (/\/agentsessions\/[^/]+$/.test(p) && req.method() === 'GET') {
      const found = state.sessions.find((s) => s.name === last);
      return found ? json(found) : json({ error: 'Not found' }, 404);
    }

    // Projects
    if (p.endsWith('/projects') && req.method() === 'GET') {
      return json({ projects: forNs(state.projects) });
    }
    if (pn.endsWith('/projects') && req.method() === 'POST') {
      const body = req.postDataJSON() || {};
      const created = {
        name: body.name || nextId('project'),
        namespace: reqNs || 'default',
        displayName: body.displayName || '',
        description: body.description || '',
        repos: [],
        agents: [],
        valid: true,
      };
      state.projects.unshift(created);
      return json(created, 201);
    }
    if (req.method() === 'DELETE' && /\/projects\/[^/]+$/.test(p) && !/\/projects\/[^/]+\/repos/.test(p)) {
      state.projects = state.projects.filter((pr) => pr.name !== last);
      return noContent();
    }
    if (req.method() === 'PUT' && /\/projects\/[^/]+$/.test(p)) {
      const idx = state.projects.findIndex((pr) => pr.name === last);
      if (idx >= 0) {
        state.projects[idx] = { ...state.projects[idx], ...(req.postDataJSON() || {}) };
        return json(state.projects[idx]);
      }
      return json({ error: 'Not found' }, 404);
    }
    // The edit form saves through PATCH { generation, spec } (the server merges spec into the stored project)
    if (req.method() === 'PATCH' && /\/projects\/[^/]+$/.test(p)) {
      const idx = state.projects.findIndex((pr) => pr.name === last);
      if (idx < 0) return json({ error: 'Not found' }, 404);
      const spec = (req.postDataJSON() || {}).spec || {};
      const updated = { ...state.projects[idx] };
      for (const key of ['displayName', 'description', 'repos', 'contexts', 'skills', 'plugins', 'credentials', 'externalSecrets', 'hindsight']) {
        if (spec[key] !== undefined) updated[key] = spec[key];
      }
      state.projects[idx] = updated;
      return json(updated);
    }
    if (/\/projects\/[^/]+$/.test(p) && req.method() === 'GET') {
      const found = state.projects.find((pr) => pr.name === last);
      return found ? json(found) : json({ error: 'Not found' }, 404);
    }

    // Teams (computed from agents; no dedicated create in the dashboard)
    if (p.endsWith('/teams') && req.method() === 'GET') {
      const items = forNs(state.teams);
      return json({ teams: items, total: items.length });
    }
    if (pn.endsWith('/teams') && req.method() === 'POST') {
      return json({ group: (req.postDataJSON() || {}).name || '', namespace: reqNs || 'default', valid: true, members: [], jobs: { running: 0, queued: 0 } }, 201);
    }
    if (/\/teams\/[^/]+$/.test(p) && req.method() === 'GET') {
      const found = state.teams.find((t) => t.group === last);
      return found ? json(found) : json({ error: 'Not found' }, 404);
    }

    // Access roles and cluster discovery
    if (p.endsWith('/access/roles') && req.method() === 'GET') {
      return json({
        roles: [
          {
            kind: 'Role',
            name: 'configmap-reader',
            namespace: state.namespace || 'default',
            rules: [{ apiGroups: [''], resources: ['configmaps'], verbs: ['get', 'list'] }],
          },
          {
            kind: 'ClusterRole',
            name: 'view',
            rules: [{ apiGroups: [''], resources: ['pods'], verbs: ['get', 'list'] }],
          },
        ],
        operatorGrantAny: true,
        canEscalateRole: true,
        canEscalateClusterRole: false,
        canUpdate: true,
      });
    }
    if (p.endsWith('/access/discovery') && req.method() === 'GET') {
      return json({
        groups: [
          {
            name: '',
            resources: [{ name: 'configmaps', namespaced: true, verbs: ['get', 'list', 'watch'] }],
          },
        ],
      });
    }
    if (/\/(agents|agentsessions|jobs)\/[^/]+\/access$/.test(p) && req.method() === 'PUT') {
      return json({ ok: true });
    }

    // Agent messaging (directory, rules, activity)
    if (p.endsWith('/a2a/v1/directory') && req.method() === 'GET') {
      return json({ entries: empty(state.a2aDirectory || []) });
    }
    if (p.endsWith('/a2a/v1/audit') && req.method() === 'GET') {
      const rows = empty(state.a2aAudit || []);
      return json({ rows, total: rows.length, truncated: false, enabled: !!state.a2aAudit });
    }
    if (p.endsWith('/a2apolicies') && req.method() === 'GET') {
      // Like the server, only the policies of the requested namespace are
      // returned, so the all-namespaces view does not list one policy once
      // per queried namespace.
      const all = empty(state.a2aPolicies || []);
      const items = reqNs ? all.filter((pol) => pol.namespace === reqNs) : all;
      return json({ items, total: items.length });
    }
    if (pn.endsWith('/a2apolicies') && req.method() === 'POST') {
      const body = req.postDataJSON() || {};
      const created = {
        name: body.name || nextId('policy'),
        namespace: 'default',
        spec: body.spec || { rules: [] },
        ready: true,
        bundleRevision: 1,
      };
      state.a2aPolicies = state.a2aPolicies || [];
      state.a2aPolicies.unshift(created);
      return json(created, 201);
    }
    if (/\/a2apolicies\/[^/]+$/.test(p) && req.method() === 'PUT') {
      if (state.a2aPutConflict) {
        return json(
          { error: 'Conflict', message: 'The A2APolicy was modified by another user. Reload the page and repeat the change.' },
          409,
        );
      }
      const body = req.postDataJSON() || {};
      state.a2aPolicies = state.a2aPolicies || [];
      const idx = state.a2aPolicies.findIndex((pol) => pol.name === last);
      const updated = { ...(idx >= 0 ? state.a2aPolicies[idx] : { name: last, namespace: 'default', ready: true }), ...body };
      if (idx >= 0) state.a2aPolicies[idx] = updated;
      else state.a2aPolicies.unshift(updated);
      return json(updated);
    }
    if (/\/a2apolicies\/[^/]+$/.test(p) && req.method() === 'DELETE') {
      state.a2aPolicies = (state.a2aPolicies || []).filter((pol) => pol.name !== last);
      return noContent();
    }
    if (/\/namespaces\/[^/]+\/a2a\/can-message$/.test(p) && req.method() === 'GET') {
      const from = url.searchParams.get('from') || '';
      const to = url.searchParams.get('to') || '';
      const action = url.searchParams.get('action') || 'send';
      return json({
        from: { kind: 'agent', name: from, agent: from, namespace: 'default' },
        to: { kind: 'agent', name: to, agent: to, namespace: 'default' },
        action,
        allowed: true,
        decision: 'allowed',
        rule: 'default/team-platform/team-mesh',
      });
    }

    // Default fallback for any other API action
    return json({ ok: true });
  });
}

module.exports = { createFixtures, installMockRoutes };
