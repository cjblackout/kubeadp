import type { CrdKind } from '../coverage';

/**
 * Explicit allow-list of CRD `.spec` paths not yet covered by dashboard forms.
 * Remove entries from this list as form controls are implemented.
 */
export const KNOWN_GAPS: Record<CrdKind, Readonly<Record<string, string>>> = {
  A2APolicy: {},
  Agent: {
    "spec.quota.provider.budgets.costUSD": "Quota provider editor exposes per-window budgets, not the aggregate total",
    "spec.quota.provider.windows.fiveHour.pacing": "Pacing applies to the weekly window only",
    "spec.worker.defaultEngine": "Default engine is selected at the Agent/template level, not per worker",
  },
  AgentSession: {},
  AgentTemplate: {
    "spec.quota.provider.budgets.costUSD": "Quota provider editor exposes per-window budgets, not the aggregate total",
    "spec.quota.provider.windows.fiveHour.pacing": "Pacing applies to the weekly window only",
    "spec.worker.defaultEngine": "Default engine is selected at the Agent/template level, not per worker",
  },
  CronJob: {
    "spec.jobTemplate.metadata.annotations{}": "CronJob form does not yet expose this field",
    "spec.jobTemplate.metadata.labels{}": "CronJob form does not yet expose this field",
    "spec.jobTemplate.spec.actionRequests[]": "Action requests are triggered via JobActionBar, not create/edit form",
    "spec.jobTemplate.spec.actionRequests[].by": "Action requests are triggered via JobActionBar, not create/edit form",
    "spec.jobTemplate.spec.actionRequests[].commit": "Action requests are triggered via JobActionBar, not create/edit form",
    "spec.jobTemplate.spec.actionRequests[].exclude[]": "Action requests are triggered via JobActionBar, not create/edit form",
    "spec.jobTemplate.spec.actionRequests[].files[]": "Action requests are triggered via JobActionBar, not create/edit form",
    "spec.jobTemplate.spec.actionRequests[].force": "Action requests are triggered via JobActionBar, not create/edit form",
    "spec.jobTemplate.spec.actionRequests[].hindsight": "Action requests are triggered via JobActionBar, not create/edit form",
    "spec.jobTemplate.spec.actionRequests[].hindsightQuery": "Action requests are triggered via JobActionBar, not create/edit form",
    "spec.jobTemplate.spec.actionRequests[].id": "Action requests are triggered via JobActionBar, not create/edit form",
    "spec.jobTemplate.spec.actionRequests[].model": "Action requests are triggered via JobActionBar, not create/edit form",
    "spec.jobTemplate.spec.actionRequests[].only[]": "Action requests are triggered via JobActionBar, not create/edit form",
    "spec.jobTemplate.spec.actionRequests[].prompt": "Action requests are triggered via JobActionBar, not create/edit form",
    "spec.jobTemplate.spec.actionRequests[].purgeLog": "Action requests are triggered via JobActionBar, not create/edit form",
    "spec.jobTemplate.spec.actionRequests[].type": "Action requests are triggered via JobActionBar, not create/edit form",
    "spec.jobTemplate.spec.attach.jobId": "Deliberate exclusion: a schedule would bind every run to the same already-finished worker job",
  },
  Job: {
    "spec.actionRequests[]": "Action requests are triggered via JobActionBar, not create/edit form",
    "spec.actionRequests[].by": "Action requests are triggered via JobActionBar, not create/edit form",
    "spec.actionRequests[].commit": "Action requests are triggered via JobActionBar, not create/edit form",
    "spec.actionRequests[].exclude[]": "Action requests are triggered via JobActionBar, not create/edit form",
    "spec.actionRequests[].files[]": "Action requests are triggered via JobActionBar, not create/edit form",
    "spec.actionRequests[].force": "Action requests are triggered via JobActionBar, not create/edit form",
    "spec.actionRequests[].hindsight": "Action requests are triggered via JobActionBar, not create/edit form",
    "spec.actionRequests[].hindsightQuery": "Action requests are triggered via JobActionBar, not create/edit form",
    "spec.actionRequests[].id": "Action requests are triggered via JobActionBar, not create/edit form",
    "spec.actionRequests[].model": "Action requests are triggered via JobActionBar, not create/edit form",
    "spec.actionRequests[].only[]": "Action requests are triggered via JobActionBar, not create/edit form",
    "spec.actionRequests[].prompt": "Action requests are triggered via JobActionBar, not create/edit form",
    "spec.actionRequests[].purgeLog": "Action requests are triggered via JobActionBar, not create/edit form",
    "spec.actionRequests[].type": "Action requests are triggered via JobActionBar, not create/edit form",
  },
  KubeadpConfig: {},
  Project: {},
  Registry: {},
  Team: {
  },
};
