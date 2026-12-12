import { defineFormRegistry } from '../fieldRegistry';

export const cronJobFieldRegistry = defineFormRegistry({
  kind: 'CronJob',
  modes: {
    create: [
      'spec.concurrencyPolicy',
      'spec.jobTemplate.spec.addDirs[]',
      'spec.jobTemplate.spec.agentRef.name',
      'spec.jobTemplate.spec.description',
      'spec.jobTemplate.spec.effort',
      'spec.jobTemplate.spec.fromPatch.text',
      'spec.jobTemplate.spec.gitRef',
      'spec.jobTemplate.spec.hindsight.bank',
      'spec.jobTemplate.spec.hindsight.enabled',
      'spec.jobTemplate.spec.hindsight.turnSync',
      'spec.jobTemplate.spec.model',
      'spec.jobTemplate.spec.plan',
      'spec.jobTemplate.spec.printTimeout',
      'spec.jobTemplate.spec.project',
      'spec.jobTemplate.spec.proxy',
      'spec.jobTemplate.spec.sandbox',
      'spec.jobTemplate.spec.templateRef.name',
      'spec.maxRetainedJobs',
      'spec.schedule',
      'spec.startingDeadlineSeconds',
      'spec.timeZone',
    ],
  },
});
