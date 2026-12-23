import { defineFormRegistry } from '../fieldRegistry';

// The Agent Messaging page edits every field of a rule: the sides (team,
// agent, role, kind, labels, identity pattern), the actions, the condition
// and the expiry.
const rulePaths = [
  'spec.rules[]',
  'spec.rules[].actions[]',
  'spec.rules[].effect',
  'spec.rules[].from.agent',
  'spec.rules[].from.labels{}',
  'spec.rules[].from.principalKind',
  'spec.rules[].from.role',
  'spec.rules[].from.spiffe',
  'spec.rules[].from.team',
  'spec.rules[].name',
  'spec.rules[].to.agent',
  'spec.rules[].to.labels{}',
  'spec.rules[].to.principalKind',
  'spec.rules[].to.role',
  'spec.rules[].to.spiffe',
  'spec.rules[].to.team',
  'spec.rules[].ttl',
  'spec.rules[].when',
];

export const a2APolicyFieldRegistry = defineFormRegistry({
  kind: 'A2APolicy',
  modes: {
    create: rulePaths,
    edit: rulePaths,
  },
});
