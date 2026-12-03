'use strict';

// kubectl wrapper — the cluster is the third independent source of truth.
// In self-proof mode there is no cluster; every call throws, which is exactly
// what a fault-injected run should do (the run must fail, never pass).

const { execFileSync } = require('child_process');
const { env } = require('./env');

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
    return json(['-n', ns, 'get', `job.kubeadp.io/${name}`, '-o', 'json']);
  },

  jobExists(ns, name) {
    if (env.selfProof) throw new Error('self-proof: no cluster');
    try {
      runKubectl(['-n', ns, 'get', `job.kubeadp.io/${name}`, '-o', 'name']);
      return true;
    } catch (e) {
      if (/not found/i.test(String(e.stderr || e))) return false;
      throw e;
    }
  },

  agentCR(ns, name) {
    return json(['-n', ns, 'get', `agent.kubeadp.io/${name}`, '-o', 'json']);
  },

  // The agent worker pod that runs the job (labeled kubeadp.io/job=<name>).
  jobPod(ns, jobName) {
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
    const out = runKubectl(['-n', ns, 'exec', podName, '--', 'cat', filePath]);
    return out;
  },

  podFileExists(ns, podName, filePath) {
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
};

module.exports = { k8s };
