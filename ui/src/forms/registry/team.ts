import { defineFormRegistry } from '../fieldRegistry';

export const teamFieldRegistry = defineFormRegistry({
  kind: 'Team',
  modes: {
    create: [
      'spec.a2a.enabled',
      'spec.description',
      'spec.displayName',
    ],
    edit: [
      'spec.a2a.enabled',
      'spec.description',
      'spec.displayName',
    ],
  },
});
