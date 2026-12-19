import type { CrdKind } from '../coverage';
import type { FormFieldRegistry } from '../fieldRegistry';
import { a2APolicyFieldRegistry } from './a2apolicy';
import { agentFieldRegistry } from './agent';
import { agentSessionFieldRegistry } from './agentsession';
import { agentTemplateFieldRegistry } from './agenttemplate';
import { cronJobFieldRegistry } from './cronjob';
import { jobFieldRegistry } from './job';
import { kubeadpConfigFieldRegistry } from './kubeadpconfig';
import { projectFieldRegistry } from './project';
import { registryFieldRegistry } from './registry';
import { teamFieldRegistry } from './team';

export { IGNORED_FIELDS } from './ignoredFields';
export { KNOWN_GAPS } from './knownGaps';

export const FORM_REGISTRIES: Record<CrdKind, FormFieldRegistry> = {
  A2APolicy: a2APolicyFieldRegistry,
  Agent: agentFieldRegistry,
  AgentSession: agentSessionFieldRegistry,
  AgentTemplate: agentTemplateFieldRegistry,
  CronJob: cronJobFieldRegistry,
  Job: jobFieldRegistry,
  KubeadpConfig: kubeadpConfigFieldRegistry,
  Project: projectFieldRegistry,
  Registry: registryFieldRegistry,
  Team: teamFieldRegistry,
};
