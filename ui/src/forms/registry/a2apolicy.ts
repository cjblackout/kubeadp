import { defineFormRegistry } from '../fieldRegistry';

export const a2APolicyFieldRegistry = defineFormRegistry({
  kind: 'A2APolicy',
  modes: {
    create: [
      'spec.rules[]',
      'spec.rules[].actions[]',
      'spec.rules[].effect',
      'spec.rules[].from.team',
      'spec.rules[].name',
      'spec.rules[].to.team',
    ],
    edit: [
      'spec.rules[]',
      'spec.rules[].actions[]',
      'spec.rules[].effect',
      'spec.rules[].from.team',
      'spec.rules[].name',
      'spec.rules[].to.team',
    ],
  },
});
