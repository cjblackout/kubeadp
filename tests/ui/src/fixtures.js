// Deterministic API fixtures and Playwright route interceptor for tests/ui.
// Allows the dashboard Playwright suite to run against the built UI alone
// without a live Kubernetes cluster.

function createFixtures() {
  const now = '2026-12-10T15:00:00Z';

  const agents = [
    {
      metadata: { name: 'worker-opencode', namespace: 'default', creationTimestamp: now },
      spec: {
        engine: 'opencode',
        role: 'worker',
        projects: ['default', 'web-app'],
        workspaceDir: '/workspace',
        port: 4096,
        maxConcurrentJobs: 2,
        serviceAccountName: 'agent-runner',
      },
      status: {
        phase: 'Running',
        readyReplicas: 1,
        replicas: 1,
        conditions: [
          { type: 'Ready', status: 'True', reason: 'Available', message: 'Agent deployment is ready', lastTransitionTime: now },
          { type: 'WorkerReachable', status: 'True', reason: 'Reachable', message: 'Worker API responded in 12ms', lastTransitionTime: now },
          { type: 'InstructionsLoaded', status: 'True', reason: 'Loaded', message: 'Loaded /etc/kubeadp-agent/instructions/global.md', lastTransitionTime: now },
          { type: 'MountsVisible', status: 'True', reason: 'Visible', message: 'All configured mounts are visible in sandbox', lastTransitionTime: now },
        ],
        worker: {
          live: true,
          bootId: 'boot-oc-01',
          observedAt: now,
          features: ['sessions.apply', 'quota.refresh'],
          capacity: { maxJobs: 2, runningJobs: 1 },
          models: ['claude-sonnet-4-20250514', 'gpt-4o'],
          projects: [
            { name: 'default', repo: 'https://github.com/example/workspace.git', branches: ['main', 'develop'] },
            { name: 'web-app', repo: 'https://github.com/example/web-app.git', branches: ['main', 'feat/ui'] },
          ],
          quota: {
            provider: 'anthropic',
            remaining: 85,
            limit: 100,
            resetAt: '2026-12-10T16:00:00Z',
          },
          instructions: {
            state: 'Loaded',
            path: '/etc/kubeadp-agent/instructions/global.md',
            sizeBytes: 1024,
          },
        },
      },
    },
    {
      metadata: { name: 'worker-claude', namespace: 'default', creationTimestamp: now },
      spec: {
        engine: 'claude-code',
        role: 'worker',
        projects: ['default'],
        workspaceDir: '/workspace',
        port: 4096,
        suspend: false,
      },
      status: {
        phase: 'Running',
        readyReplicas: 1,
        replicas: 1,
        conditions: [
          { type: 'Ready', status: 'True', reason: 'Available', message: 'Ready', lastTransitionTime: now },
        ],
        worker: {
          live: true,
          bootId: 'boot-cc-01',
          observedAt: now,
          capacity: { maxJobs: 1, runningJobs: 0 },
          models: ['claude-sonnet-4-20250514'],
          projects: [{ name: 'default', repo: 'https://github.com/example/workspace.git', branches: ['main'] }],
        },
      },
    },
    {
      metadata: { name: 'orch-antigravity', namespace: 'default', creationTimestamp: now },
      spec: {
        engine: 'antigravity',
        role: 'orchestrator',
        projects: ['default'],
        workspaceDir: '/workspace',
        port: 4096,
        peerGroup: 'core-team',
      },
      status: {
        phase: 'Running',
        readyReplicas: 1,
        replicas: 1,
        conditions: [
          { type: 'Ready', status: 'True', reason: 'Available', message: 'Orchestrator ready', lastTransitionTime: now },
        ],
        worker: {
          live: true,
          bootId: 'boot-ag-01',
          observedAt: now,
          features: ['sessions.apply'],
          models: ['gemini-2.5-pro'],
        },
      },
    },
  ];

  const jobs = [
    {
      metadata: { name: 'job-running-01', namespace: 'default', creationTimestamp: now },
      spec: {
        agentRef: { name: 'worker-opencode' },
        project: 'web-app',
        gitRef: 'main',
        prompt: 'Add unit tests for the dashboard header component.',
      },
      status: {
        phase: 'Running',
        jobId: 'wrk-job-101',
        startTime: now,
        worker: { live: true, status: 'running', observedAt: now },
        conditions: [{ type: 'Running', status: 'True', reason: 'JobRunning', message: 'Job is executing', lastTransitionTime: now }],
      },
    },
    {
      metadata: { name: 'job-completed-02', namespace: 'default', creationTimestamp: now },
      spec: {
        agentRef: { name: 'worker-claude' },
        project: 'default',
        gitRef: 'main',
        prompt: 'Audit API route authorization rules.',
      },
      status: {
        phase: 'Completed',
        jobId: 'wrk-job-102',
        startTime: now,
        completionTime: now,
        worker: { live: true, status: 'completed', observedAt: now },
        conditions: [{ type: 'Completed', status: 'True', reason: 'JobSucceeded', message: 'Completed successfully', lastTransitionTime: now }],
      },
    },
    {
      metadata: { name: 'job-lost-03', namespace: 'default', creationTimestamp: now },
      spec: {
        agentRef: { name: 'worker-opencode' },
        project: 'default',
        prompt: 'Verify lost job handling.',
      },
      status: {
        phase: 'Failed',
        jobId: 'wrk-job-103',
        worker: { live: false, status: 'lost', observedAt: now },
        conditions: [{ type: 'Failed', status: 'True', reason: 'WorkerJobLost', message: 'Worker no longer knows this job', lastTransitionTime: now }],
      },
    },
  ];

  const templates = [
    {
      metadata: { name: 'tpl-devbox', namespace: 'default', creationTimestamp: now },
      spec: { engine: 'opencode', workspaceDir: '/workspace', maxConcurrentJobs: 2 },
    },
  ];

  const cronjobs = [
    {
      metadata: { name: 'nightly-audit', namespace: 'default', creationTimestamp: now },
      spec: {
        schedule: '0 2 * * *',
        concurrencyPolicy: 'Forbid',
        suspend: false,
        jobTemplate: { spec: { agentRef: { name: 'worker-opencode' }, prompt: 'Run nightly audit' } },
      },
      status: { lastScheduleTime: now, active: [] },
    },
  ];

  const sessions = [
    {
      metadata: { name: 'session-orch-01', namespace: 'default', creationTimestamp: now },
      spec: { agentRef: { name: 'orch-antigravity' }, repo: 'https://github.com/example/workspace.git' },
      status: { phase: 'Running', engine: 'antigravity', engineReady: true },
    },
  ];

  const projects = [
    {
      metadata: { name: 'default', namespace: 'default', creationTimestamp: now },
      spec: { displayName: 'Default Workspace', repos: [{ name: 'workspace', url: 'https://github.com/example/workspace.git' }] },
      status: { conditions: [{ type: 'Valid', status: 'True', reason: 'Valid', message: 'Project valid' }] },
    },
    {
      metadata: { name: 'web-app', namespace: 'default', creationTimestamp: now },
      spec: { displayName: 'Web App', repos: [{ name: 'web-app', url: 'https://github.com/example/web-app.git' }] },
      status: { conditions: [{ type: 'Valid', status: 'True', reason: 'Valid', message: 'Project valid' }] },
    },
  ];

  const teams = [
    {
      name: 'core-team',
      namespace: 'default',
      agents: ['orch-antigravity'],
      members: 1,
    },
  ];

  const serviceAccounts = [
    { metadata: { name: 'agent-runner', namespace: 'default', creationTimestamp: now }, secrets: [] },
    { metadata: { name: 'readonly-viewer', namespace: 'default', creationTimestamp: now }, secrets: [] },
  ];

  const registries = [
    {
      metadata: { name: 'official-catalog', namespace: 'default', creationTimestamp: now },
      spec: { url: 'https://github.com/example/kubeadp-registry.git' },
      status: {
        phase: 'Ready',
        images: [{ name: 'devbox', image: 'ghcr.io/example/devbox:latest' }],
        skills: [{ name: 'code-review', description: 'Automated code review skill' }],
        plugins: [{ name: 'a2a-bridge', package: '@example/a2a-bridge' }],
      },
    },
  ];

  const config = {
    metadata: { name: 'cluster' },
    spec: {
      ttlSecondsAfterFinished: 86400,
      maxRetainedJobs: 50,
    },
  };

  return {
    emptyMode: false,
    errorMode: false,
    delayMs: 0,
    info: { version: 'v0.1.0-test', namespaces: ['default', 'kubeadp-system'], authMode: 'token' },
    namespaces: ['default', 'kubeadp-system'],
    config,
    agents,
    jobs,
    templates,
    cronjobs,
    sessions,
    projects,
    teams,
    serviceAccounts,
    registries,
  };
}

async function installMockRoutes(page, state) {
  await page.route('**/*', async (route) => {
    const req = route.request();
    const url = new URL(req.url());
    const p = url.pathname;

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

    if (p === '/api/v1/info') return json(state.info);
    if (p === '/api/v1/namespaces') return json({ namespaces: state.namespaces });
    if (p === '/api/v1/config') return json(state.config);

    const listOrEmpty = (arr) => json({ items: state.emptyMode ? [] : arr });

    if (p.endsWith('/jobs') && req.method() === 'GET') return listOrEmpty(state.jobs);
    if (p.endsWith('/jobs') && req.method() === 'POST') {
      const body = req.postDataJSON() || {};
      const created = {
        metadata: { name: body.name || `job-${Date.now()}`, namespace: 'default', creationTimestamp: new Date().toISOString() },
        spec: body.spec || body,
        status: { phase: 'Pending', jobId: `wrk-${Date.now()}` },
      };
      state.jobs.unshift(created);
      return json(created, 201);
    }
    if (/\/jobs\/[^/]+$/.test(p) && req.method() === 'GET') {
      const name = p.split('/').pop();
      const found = state.jobs.find((j) => j.metadata.name === name);
      return found ? json(found) : json({ error: 'Not found' }, 404);
    }
    if (/\/jobs\/[^/]+\/logs$/.test(p)) {
      return json({
        logs: '2026-12-10T15:00:01Z [info] Starting job execution...\n2026-12-10T15:00:02Z [info] Completed step 1\n',
        events: [
          { type: 'step_start', timestamp: '2026-12-10T15:00:01Z', message: 'Step 1 started' },
          { type: 'tool_use', timestamp: '2026-12-10T15:00:02Z', tool: 'read_file', message: 'Read package.json' },
        ],
      });
    }

    if (p.endsWith('/agents') && req.method() === 'GET') return listOrEmpty(state.agents);
    if (p.endsWith('/agents') && req.method() === 'POST') {
      const body = req.postDataJSON() || {};
      const created = {
        metadata: { name: body.name || `agent-${Date.now()}`, namespace: 'default', creationTimestamp: new Date().toISOString() },
        spec: body.spec || body,
        status: { phase: 'Running', readyReplicas: 1, replicas: 1, conditions: [] },
      };
      state.agents.unshift(created);
      return json(created, 201);
    }
    if (/\/agents\/[^/]+$/.test(p) && req.method() === 'GET') {
      const name = p.split('/').pop();
      const found = state.agents.find((a) => a.metadata.name === name);
      return found ? json(found) : json({ error: 'Not found' }, 404);
    }
    if (/\/agents\/[^/]+$/.test(p) && req.method() === 'PUT') {
      const name = p.split('/').pop();
      const body = req.postDataJSON() || {};
      const idx = state.agents.findIndex((a) => a.metadata.name === name);
      if (idx >= 0) {
        state.agents[idx] = { ...state.agents[idx], ...body };
        return json(state.agents[idx]);
      }
      return json({ error: 'Not found' }, 404);
    }
    if (/\/agents\/[^/]+\/quota(\/refresh)?$/.test(p)) {
      return json({ provider: 'anthropic', remaining: 84, limit: 100, resetAt: '2026-12-10T16:00:00Z' });
    }
    if (/\/agents\/[^/]+\/logs$/.test(p)) {
      return json({ logs: '2026-12-10T15:00:00Z [worker] Listening on :4096\n' });
    }

    if (p.endsWith('/agenttemplates') || p.endsWith('/templates')) return listOrEmpty(state.templates);
    if (/\/(agenttemplates|templates)\/[^/]+$/.test(p)) {
      const name = p.split('/').pop();
      const found = state.templates.find((t) => t.metadata.name === name);
      return found ? json(found) : json({ error: 'Not found' }, 404);
    }

    if (p.endsWith('/cronjobs')) return listOrEmpty(state.cronjobs);
    if (/\/cronjobs\/[^/]+$/.test(p)) {
      const name = p.split('/').pop();
      const found = state.cronjobs.find((c) => c.metadata.name === name);
      return found ? json(found) : json({ error: 'Not found' }, 404);
    }

    if (p.endsWith('/agentsessions')) return listOrEmpty(state.sessions);
    if (p.endsWith('/projects') && req.method() === 'GET') return listOrEmpty(state.projects);
    if (p.endsWith('/projects') && req.method() === 'POST') {
      const body = req.postDataJSON() || {};
      const created = {
        name: body.name || `project-${Date.now()}`,
        metadata: { name: body.name || `project-${Date.now()}`, namespace: 'default', creationTimestamp: new Date().toISOString() },
        spec: { displayName: body.displayName, description: body.description },
        status: { conditions: [{ type: 'Valid', status: 'Unknown', reason: 'Pending', message: 'Project created' }] },
      };
      state.projects.unshift(created);
      return json(created, 201);
    }
    if (p.endsWith('/teams') && req.method() === 'GET') return listOrEmpty(state.teams);
    if (p.endsWith('/teams') && req.method() === 'POST') {
      const body = req.postDataJSON() || {};
      const created = {
        name: body.name || `team-${Date.now()}`,
        namespace: 'default',
        agents: [],
        members: 0,
      };
      state.teams.unshift(created);
      return json(created, 201);
    }
    if (/\/teams\/[^/]+$/.test(p)) {
      const name = p.split('/').pop();
      const found = state.teams.find((t) => t.name === name);
      return found ? json(found) : json({ error: 'Not found' }, 404);
    }

    if (p.endsWith('/serviceaccounts')) return listOrEmpty(state.serviceAccounts);
    if (p.endsWith('/registries')) return listOrEmpty(state.registries);
    if (/\/registries\/[^/]+$/.test(p)) {
      const name = p.split('/').pop();
      const found = state.registries.find((r) => r.metadata.name === name);
      return found ? json(found) : json({ error: 'Not found' }, 404);
    }

    // Default fallback for any other API action
    return json({ ok: true });
  });
}

module.exports = { createFixtures, installMockRoutes };
