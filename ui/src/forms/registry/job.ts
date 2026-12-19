import { defineFormRegistry } from '../fieldRegistry';

export const jobFieldRegistry = defineFormRegistry({
  kind: 'Job',
  modes: {
    create: [
      'spec.addDirs[]',
      'spec.agentRef.name',
      'spec.attach.jobId',
      'spec.description',
      'spec.effort',
      'spec.fromPatch.text',
      'spec.gitRef',
      'spec.hindsight.bank',
      'spec.hindsight.enabled',
      'spec.hindsight.turnSync',
      'spec.model',
      'spec.plan',
      'spec.printTimeout',
      'spec.project',
      'spec.proxy',
      'spec.sandbox',
      'spec.templateRef.name',
      'spec.timeout',
    ],
  },
});
