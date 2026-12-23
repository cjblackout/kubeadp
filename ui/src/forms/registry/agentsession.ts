import { defineFormRegistry } from '../fieldRegistry';

export const agentSessionFieldRegistry = defineFormRegistry({
  kind: 'AgentSession',
  modes: {
    create: [
      'spec.access.roles[]',
      'spec.access.roles[].kind',
      'spec.access.roles[].name',
      'spec.access.roles[].namespace',
      'spec.access.rules[]',
      'spec.access.rules[].apiGroups[]',
      'spec.access.rules[].namespace',
      'spec.access.rules[].resourceNames[]',
      'spec.access.rules[].resources[]',
      'spec.access.rules[].verbs[]',
      'spec.project',
    ],
    edit: [
      'spec.access.roles[]',
      'spec.access.roles[].kind',
      'spec.access.roles[].name',
      'spec.access.roles[].namespace',
      'spec.access.rules[]',
      'spec.access.rules[].apiGroups[]',
      'spec.access.rules[].namespace',
      'spec.access.rules[].resourceNames[]',
      'spec.access.rules[].resources[]',
      'spec.access.rules[].verbs[]',
      'spec.project',
    ],
  },
});