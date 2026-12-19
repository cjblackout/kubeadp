import { defineFormRegistry } from '../fieldRegistry';

export const teamFieldRegistry = defineFormRegistry({
  kind: 'Team',
  modes: {
    create: [
      'spec.a2a.enabled',
      'spec.a2a.maxMessageBytes',
      'spec.a2a.rateLimit.burst',
      'spec.a2a.rateLimit.requestsPerMinute',
      'spec.defaults.engine',
      'spec.defaults.maxConcurrentJobs',
      'spec.defaults.projects[]',
      'spec.defaults.quota',
      'spec.defaults.sandbox',
      'spec.defaults.templateRef.name',
      'spec.description',
      'spec.displayName',
      'spec.suspend',
    ],
    edit: [
      'spec.a2a.enabled',
      'spec.a2a.maxMessageBytes',
      'spec.a2a.rateLimit.burst',
      'spec.a2a.rateLimit.requestsPerMinute',
      'spec.defaults.engine',
      'spec.defaults.maxConcurrentJobs',
      'spec.defaults.projects[]',
      'spec.defaults.quota',
      'spec.defaults.sandbox',
      'spec.defaults.templateRef.name',
      'spec.description',
      'spec.displayName',
      'spec.suspend',
    ],
  },
});
