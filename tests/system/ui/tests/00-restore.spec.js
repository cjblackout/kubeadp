'use strict';

// Cross-project fixture restore (CONTRACT.md §8).
//
// The four device/theme projects all assert on the SAME fixture job, and
// spec 05 mutates it (retry + kill). run.sh re-establishes the fixture between
// projects by setting J1_RESTORE_CMD (a shell command the journey/core layer
// provides, e.g. re-running the J1 helper against the cluster). This spec runs
// it once per project, before any other spec, so every project starts from a
// Completed/done job.
//
// If J1_RESTORE_CMD is not set, run.sh restricts the run to a single project
// (RUN_SINGLE_PROJECT=1) and this spec only validates that restriction.

const { test } = require('@playwright/test');
const { env } = require('../lib/env');
const { fail } = require('../lib/assert');

test.describe('fixture restore (between projects)', () => {
  test('restores the J1 fixture before this project runs', async ({}) => {
    if (env.selfProof) {
      // self-proof: this hook has no cluster to talk to. It must not silently
      // pass — a passing case against the fault target is the exact bug
      // --self-proof exists to catch.
      fail('self-proof: restore hook has no cluster; the case must not pass against the stub');
    }
    const cmd = process.env.J1_RESTORE_CMD;
    const singleProject = process.env.RUN_SINGLE_PROJECT === '1';
    if (!cmd) {
      if (!singleProject) {
        throw new Error(
          'J1_RESTORE_CMD is not set but this run is multi-project; ' +
            'run.sh must either export J1_RESTORE_CMD or restrict to a single project (CONTRACT.md §8)',
        );
      }
      return; // single project: nothing to restore, 05 may mutate freely
    }

    const { execFileSync } = require('child_process');
    try {
      execFileSync('sh', ['-c', cmd], {
        encoding: 'utf8',
        stdio: ['pipe', 'pipe', 'pipe'],
        timeout: 300000,
      });
    } catch (e) {
      const stderr = ((e.stderr || '') + '\n' + (e.stdout || '')).toString().slice(0, 800);
      throw new Error(`J1_RESTORE_CMD failed (the fixture must be re-established): ${stderr}`);
    }

    // The restore must have left the job Completed/done again — verify through
    // the independent REST client, not by trusting the command's exit code.
    const { rest } = require('../lib/rest');
    const { equal } = require('../lib/assert');
    const job = await rest.job(env.ns, env.jobName);
    equal(job.phase, 'Completed', 'restore left the job in phase Completed');
    equal((job.worker || {}).status, 'done', 'restore left the worker done');
  });
});
