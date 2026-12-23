import { defineFormRegistry } from '../fieldRegistry';

export const agentTemplateFieldRegistry = defineFormRegistry({
  kind: 'AgentTemplate',
  modes: {
    create: [
      'spec.command[]',
      'spec.engine',
      'spec.maxConcurrentJobs',
      'spec.plugins[]',
      'spec.projectRef.name',
      'spec.plugins[].name',
      'spec.plugins[].target',
      'spec.role',
      'spec.skills[]',
      'spec.skills[].git.names[]',
      'spec.skills[].git.path',
      'spec.skills[].git.ref',
      'spec.skills[].git.repository',
      'spec.skills[].name',
      'spec.teamRef.name',
      'spec.updatePolicy.maxWait',
      'spec.worker.defaultModel',
      'spec.worker.maxParallel',
      'spec.workspaceDir',
    ],
  },
  coveredSubtrees: ['spec.podSpec'],
});
