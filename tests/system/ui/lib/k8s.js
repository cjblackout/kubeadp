'use strict';

// kubectl wrapper — the cluster is the third independent source of truth.
//
// In self-proof mode there is no cluster. Instead of throwing (which would make
// every kubectl-backed case die in setup before reaching a comparison), the
// methods below return DETERMINISTIC, WELL-FORMED but DELIBERATELY WRONG stand-
// in objects. That keeps the negative control meaningful: the case navigates,
// reaches its comparisons, and fails on a value (the CR does not agree with the
// API / fixture), exactly the failure a broken product should produce.
//
// The stand-ins are synthetic and fixed: they never talk to kubectl.

const { execFileSync } = require('child_process');
const { env } = require('./env');

// Offline mode: there is no cluster, but the stub IS the system under test and
// it stores every object as the CR it would be on a real cluster (metadata /
// spec / status, plus the flattened API fields the REST view shows). The CR
// source offline is therefore the stub itself: one object, both views.
async function stubObject(ns, path) {
  const url = `${env.serverUrl}/api/v1/namespaces/${ns}/${path}`;
  const res = await fetch(url, {
    headers: env.token ? { Authorization: `Bearer ${env.token}` } : {},
  });
  if (res.status === 404) return null;
  if (res.status < 200 || res.status >= 300) {
    const t = await res.text().catch(() => '');
    throw new Error(`stub GET ${url} -> ${res.status}: ${t.slice(0, 200)}`);
  }
  return res.json();
}

// Self-proof stand-ins for the absent cluster. Fixed and well-formed, but every
// value that a case compares against the API/fixture is deliberately wrong so
// that the corresponding comparison fails on a value rather than a timeout.
function selfProofJobCR(ns, name) {
  return {
    apiVersion: 'kubeadp.io/v1',
    kind: 'Job',
    metadata: { name, namespace: ns },
    spec: {
      description: 'stub cr description',
      agentRef: { name: 'stub-agent' },
    },
    // phase/jobId/worker.status mirror the API's (wrong) values so the
    // API-vs-CR consistency checks hold and the case reaches the fixture
    // comparisons (and the UI); spec.description + spec.agentRef.name above are
    // the deliberately wrong CR fields.
    status: {
      phase: 'Completed',
      jobId: 'stub-job-id-0000',
      worker: { status: 'running', commit: '000000000000' },
    },
  };
}

function selfProofAgentCR(ns, name) {
  return {
    apiVersion: 'kubeadp.io/v1',
    kind: 'Agent',
    metadata: { name, namespace: ns },
    spec: { engine: 'stub-engine', hosts: ['jobs'] },
  };
}

function selfProofSessionCR(ns, name) {
  return {
    apiVersion: 'kubeadp.io/v1alpha1',
    kind: 'AgentSession',
    metadata: { name, namespace: ns, uid: 'stub-session-uid' },
    spec: {
      agentRef: { name: 'stub-agent' },
      displayName: 'stub display name',
      model: 'stub-model',
    },
    status: { phase: 'Pending' },
  };
}

function selfProofCronJobCR(ns, name) {
  return {
    apiVersion: 'kubeadp.io/v1',
    kind: 'CronJob',
    metadata: { name, namespace: ns },
    spec: {
      // Deliberately wrong against the submitted values: the schedule and the
      // jobTemplate prompt do not agree with what the case created through
      // the console, so the CR-vs-submitted comparison fails on a value.
      schedule: '0 4 * * *',
      timeZone: 'UTC',
      concurrencyPolicy: 'Forbid',
      jobTemplate: {
        spec: {
          description: 'stub cr description',
          agentRef: { name: 'stub-agent' },
        },
      },
    },
  };
}

function runKubectl(args, { input } = {}) {
  if (env.selfProof) {
    throw new Error('self-proof: no cluster behind the stub; kubectl assertions are expected to be unreachable');
  }
  try {
    const out = execFileSync('kubectl', args, {
      input,
      encoding: 'utf8',
      stdio: ['pipe', 'pipe', 'pipe'],
      timeout: 60000,
    });
    return out;
  } catch (e) {
    const stderr = (e.stderr || String(e)).toString().trim().slice(0, 400);
    throw new Error(`kubectl ${args.join(' ')} failed: ${stderr}`);
  }
}

function json(args) {
  const out = runKubectl(args);
  try {
    return JSON.parse(out);
  } catch (e) {
    throw new Error(`kubectl output was not JSON: ${out.slice(0, 200)}`);
  }
}

const k8s = {
  // Job CR (spec + status). The CR is the durable record of everything the API
  // and the dashboard display.
  async jobCR(ns, name) {
    if (env.offline) {
      const o = await stubObject(ns, `jobs/${name}`);
      if (!o) throw new Error(`job ${ns}/${name} not found in the stub`);
      return o;
    }
    if (env.selfProof) return selfProofJobCR(ns, name);
    return json(['-n', ns, 'get', `job.kubeadp.io/${name}`, '-o', 'json']);
  },

  async jobExists(ns, name) {
    if (env.offline) return (await stubObject(ns, `jobs/${name}`)) !== null;
    if (env.selfProof) return false;
    try {
      runKubectl(['-n', ns, 'get', `job.kubeadp.io/${name}`, '-o', 'name']);
      return true;
    } catch (e) {
      if (/not found/i.test(String(e.stderr || e))) return false;
      throw e;
    }
  },

  async agentCR(ns, name) {
    if (env.offline) {
      const o = await stubObject(ns, `agents/${name}`);
      if (!o) throw new Error(`agent ${ns}/${name} not found in the stub`);
      return o;
    }
    if (env.selfProof) return selfProofAgentCR(ns, name);
    return json(['-n', ns, 'get', `agent.kubeadp.io/${name}`, '-o', 'json']);
  },

  async cronJobCR(ns, name) {
    if (env.offline) {
      const o = await stubObject(ns, `cronjobs/${name}`);
      if (!o) throw new Error(`cronjob ${ns}/${name} not found in the stub`);
      return o;
    }
    if (env.selfProof) return selfProofCronJobCR(ns, name);
    return json(['-n', ns, 'get', `cronjob.kubeadp.io/${name}`, '-o', 'json']);
  },

  async sessionCR(ns, name) {
    if (env.offline) {
      const o = await stubObject(ns, `agentsessions/${name}`);
      if (!o) throw new Error(`session ${ns}/${name} not found in the stub`);
      return o;
    }
    if (env.selfProof) return selfProofSessionCR(ns, name);
    return json(['-n', ns, 'get', `agentsession.kubeadp.io/${name}`, '-o', 'json']);
  },

  // Generic API-server object read for any console form kind (kubeadp CRDs
  // and Kubernetes Role). Used by 75-form-fields.spec.js so comparisons read
  // the real API server object, never the console's own REST view.
  async resourceCR(kind, ns, name) {
    const map = {
      Team: { res: 'team.kubeadp.io', rest: 'teams', namespaced: true },
      Project: { res: 'project.kubeadp.io', rest: 'projects', namespaced: true },
      Agent: { res: 'agent.kubeadp.io', rest: 'agents', namespaced: true },
      AgentTemplate: { res: 'agenttemplate.kubeadp.io', rest: 'agenttemplates', namespaced: true },
      Job: { res: 'job.kubeadp.io', rest: 'jobs', namespaced: true },
      CronJob: { res: 'cronjob.kubeadp.io', rest: 'cronjobs', namespaced: true },
      AgentSession: { res: 'agentsession.kubeadp.io', rest: 'agentsessions', namespaced: true },
      A2APolicy: { res: 'a2apolicy.kubeadp.io', rest: 'a2apolicies', namespaced: true },
      KubeadpConfig: { res: 'kubeadpconfig.kubeadp.io', rest: 'config', namespaced: false },
      Role: { res: 'role.rbac.authorization.k8s.io', rest: 'roles', namespaced: true },
    };
    const info = map[kind];
    if (!info) throw new Error(`k8s.resourceCR: unknown kind ${kind}`);
    if (env.offline) {
      const p = info.namespaced ? `${info.rest}/${name}` : info.rest;
      const o = await stubObject(ns, p);
      if (!o) throw new Error(`${kind} ${ns}/${name} not found in the stub`);
      return o;
    }
    if (env.selfProof) {
      return { apiVersion: 'kubeadp.io/v1alpha1', kind, metadata: { name, namespace: info.namespaced ? ns : undefined }, spec: {} };
    }
    if (!info.namespaced) {
      return json(['get', `${info.res}/${name}`, '-o', 'json']);
    }
    return json(['-n', ns, 'get', `${info.res}/${name}`, '-o', 'json']);
  },

  deleteResource(kind, ns, name) {
    if (env.offline || env.selfProof) return;
    const map = {
      Team: 'team.kubeadp.io',
      Project: 'project.kubeadp.io',
      Agent: 'agent.kubeadp.io',
      AgentTemplate: 'agenttemplate.kubeadp.io',
      Job: 'job.kubeadp.io',
      CronJob: 'cronjob.kubeadp.io',
      AgentSession: 'agentsession.kubeadp.io',
      A2APolicy: 'a2apolicy.kubeadp.io',
      Role: 'role.rbac.authorization.k8s.io',
    };
    const res = map[kind];
    if (!res) return;
    runKubectl(['-n', ns, 'delete', `${res}/${name}`, '--ignore-not-found=true']);
  },

  // Read a file from the worktree on the agent pod — filesystem truth.
  async podFile(ns, podName, filePath) {
    if (env.offline || env.selfProof) return 'STUB FILE CONTENT\n';
    const out = runKubectl(['-n', ns, 'exec', podName, '--', 'cat', filePath]);
    return out;
  },

  async podFileExists(ns, podName, filePath) {
    if (env.offline) return true;
    if (env.selfProof) return false;
    try {
      runKubectl(['-n', ns, 'exec', podName, '--', 'test', '-f', filePath]);
      return true;
    } catch (e) {
      if (/No such file/i.test(String(e.stderr || e))) return false;
      throw e;
    }
  },

  podExec(ns, podName, cmdArgs) {
    if (env.offline) return '';
    return runKubectl(['-n', ns, 'exec', podName, '--', ...cmdArgs]);
  },

  async agentServerPod(ns, agentName) {
    if (env.offline || env.selfProof) return { metadata: { name: `${agentName}-server-0` } };
    const selector = `app.kubernetes.io/component=server,app.kubernetes.io/instance=${agentName},kubeadp.io/agent=${agentName}`;
    const res = json(['-n', ns, 'get', 'pods', '-l', selector, '-o', 'json']);
    const pods = (res.items || []).filter(
      (p) => p.status && p.status.phase === 'Running' && !(p.metadata && p.metadata.deletionTimestamp),
    );
    if (pods.length === 0) {
      throw new Error(`no running server pod found for agent ${agentName} in ${ns}`);
    }
    return pods[0];
  },

  // The job's worktree file. Offline the worktree IS the stub's job files, so
  // the content comes back through the stub's /cat (the stub's worker job id
  // equals the job name).
  async podWorktreeFile(ns, podName, worktreeRoot, jobId, relPath) {
    if (env.offline) {
      const url = `${env.serverUrl}/api/v1/namespaces/${ns}/jobs/${jobId}/cat?path=${encodeURIComponent(relPath.replace(/^\//, ''))}`;
      const res = await fetch(url, { headers: env.token ? { Authorization: `Bearer ${env.token}` } : {} });
      if (res.status < 200 || res.status >= 300) {
        throw new Error(`stub worktree cat ${ns}/${jobId}/${relPath} -> ${res.status}`);
      }
      return res.text();
    }
    if (env.selfProof) return 'STUB FILE CONTENT\n';
    const root = worktreeRoot.replace(/\/$/, '');
    const rel = relPath.replace(/^\//, '');
    const cmd = `cat ${root}/*/jobs/${jobId}/${rel}`;
    return runKubectl(['-n', ns, 'exec', podName, '-c', 'kubeadp-agent', '--', 'sh', '-c', cmd]);
  },

  podWorktreeFileExists(ns, podName, worktreeRoot, jobId, relPath) {
    if (env.selfProof) return false;
    const root = worktreeRoot.replace(/\/$/, '');
    const rel = relPath.replace(/^\//, '');
    const cmd = `test -f ${root}/*/jobs/${jobId}/${rel} && echo yes || echo no`;
    return runKubectl(['-n', ns, 'exec', podName, '-c', 'kubeadp-agent', '--', 'sh', '-c', cmd]).trim() === 'yes';
  },

  writePodWorktreeFile(ns, podName, worktreeRoot, jobId, relPath, content) {
    if (env.selfProof) return;
    const root = worktreeRoot.replace(/\/$/, '');
    const rel = relPath.replace(/^\//, '');
    const b64 = Buffer.from(content, 'utf8').toString('base64');
    const cmd = `f=$(echo ${root}/*/jobs/${jobId})/${rel}; mkdir -p "$(dirname "$f")" && printf '%s' '${b64}' | base64 -d > "$f"`;
    runKubectl(['-n', ns, 'exec', podName, '-c', 'kubeadp-agent', '--', 'sh', '-c', cmd]);
  },
};

module.exports = { k8s };
