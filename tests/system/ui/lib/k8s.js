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
    // phase/jobId/podName/worker.status mirror the API's (wrong) values so the
    // API-vs-CR consistency checks hold and the case reaches the fixture
    // comparisons (and the UI); spec.description + spec.agentRef.name above are
    // the deliberately wrong CR fields.
    status: {
      phase: 'Completed',
      jobId: 'stub-job-id-0000',
      podName: 'stub-pod-0000',
      worker: { status: 'running', commit: '000000000000' },
    },
  };
}

function selfProofAgentCR(ns, name) {
  return {
    apiVersion: 'kubeadp.io/v1',
    kind: 'Agent',
    metadata: { name, namespace: ns },
    spec: { engine: 'stub-engine', role: 'worker' },
  };
}

function selfProofJobPod(ns, jobName) {
  return {
    apiVersion: 'v1',
    kind: 'Pod',
    metadata: { name: 'stub-pod-0000', namespace: ns, labels: { 'kubeadp.io/job': jobName } },
    status: { phase: 'Running' },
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
  jobCR(ns, name) {
    if (env.selfProof) return selfProofJobCR(ns, name);
    return json(['-n', ns, 'get', `job.kubeadp.io/${name}`, '-o', 'json']);
  },

  jobExists(ns, name) {
    if (env.selfProof) return false;
    try {
      runKubectl(['-n', ns, 'get', `job.kubeadp.io/${name}`, '-o', 'name']);
      return true;
    } catch (e) {
      if (/not found/i.test(String(e.stderr || e))) return false;
      throw e;
    }
  },

  agentCR(ns, name) {
    if (env.selfProof) return selfProofAgentCR(ns, name);
    return json(['-n', ns, 'get', `agent.kubeadp.io/${name}`, '-o', 'json']);
  },

  // The agent worker pod that runs the job (labeled kubeadp.io/job=<name>).
  jobPod(ns, jobName) {
    if (env.selfProof) return selfProofJobPod(ns, jobName);
    const list = json(['-n', ns, 'get', 'pods', '-l', `kubeadp.io/job=${jobName}`, '-o', 'json']);
    const items = (list.items || []).filter((p) => p.status && p.status.phase === 'Running');
    const pods = items.length ? items : list.items || [];
    if (pods.length !== 1) {
      throw new Error(`expected exactly one job pod for ${ns}/${jobName}, found ${pods.length}`);
    }
    return pods[0];
  },

  jobPodName(ns, jobName) {
    return k8s.jobPod(ns, jobName).metadata.name;
  },

  // Read a file from the worktree on the agent pod — filesystem truth.
  podFile(ns, podName, filePath) {
    if (env.selfProof) return 'STUB FILE CONTENT\n';
    const out = runKubectl(['-n', ns, 'exec', podName, '--', 'cat', filePath]);
    return out;
  },

  podFileExists(ns, podName, filePath) {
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
    return runKubectl(['-n', ns, 'exec', podName, '--', ...cmdArgs]);
  },

  agentServerPod(ns, agentName) {
    if (env.selfProof) return { metadata: { name: `${agentName}-server-0` } };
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

  podWorktreeFile(ns, podName, worktreeRoot, jobId, relPath) {
    if (env.selfProof) return 'STUB FILE CONTENT\n';
    const root = worktreeRoot.replace(/\/$/, '');
    const rel = relPath.replace(/^\//, '');
    const cmd = `cat ${root}/.agent-jobs/*/${jobId}/${rel}`;
    return runKubectl(['-n', ns, 'exec', podName, '-c', 'kubeadp-agent', '--', 'sh', '-c', cmd]);
  },

  podWorktreeFileExists(ns, podName, worktreeRoot, jobId, relPath) {
    if (env.selfProof) return false;
    const root = worktreeRoot.replace(/\/$/, '');
    const rel = relPath.replace(/^\//, '');
    const cmd = `test -f ${root}/.agent-jobs/*/${jobId}/${rel} && echo yes || echo no`;
    return runKubectl(['-n', ns, 'exec', podName, '-c', 'kubeadp-agent', '--', 'sh', '-c', cmd]).trim() === 'yes';
  },

  writePodWorktreeFile(ns, podName, worktreeRoot, jobId, relPath, content) {
    if (env.selfProof) return;
    const root = worktreeRoot.replace(/\/$/, '');
    const rel = relPath.replace(/^\//, '');
    const b64 = Buffer.from(content, 'utf8').toString('base64');
    const cmd = `f=$(echo ${root}/.agent-jobs/*/${jobId})/${rel}; mkdir -p "$(dirname "$f")" && printf '%s' '${b64}' | base64 -d > "$f"`;
    runKubectl(['-n', ns, 'exec', podName, '-c', 'kubeadp-agent', '--', 'sh', '-c', cmd]);
  },
};

module.exports = { k8s };
