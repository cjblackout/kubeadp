import { defineFormRegistry } from '../fieldRegistry';

const paths = [
  'spec.agentRef.name',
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
  'spec.claudeArgs[]',
  'spec.crashWindowSecs',
  'spec.displayName',
  'spec.failedCooldownSecs',
  'spec.grants.env[]',
  'spec.grants.roPaths[]',
  'spec.grants.rwPaths[]',
  'spec.hangTimeoutSecs',
  'spec.hindsight.autoRetain',
  'spec.hindsight.enabled',
  'spec.hindsight.tag',
  'spec.hindsight.turnSync',
  'spec.instructions.key',
  'spec.instructions.name',
  'spec.instructions.optional',
  'spec.killGraceSecs',
  'spec.maxCrashes',
  'spec.project',
  'spec.readinessPollSecs',
  'spec.remoteControl',
  'spec.remoteName',
  'spec.repo.ref',
  'spec.repo.secretRef.name',
  'spec.repo.url',
  'spec.sandbox',
  'spec.sessionId',
  'spec.share.allowedIPs[]',
  'spec.share.enabled',
  'spec.share.expiresAt',
  'spec.share.readOnly',
  'spec.suspended',
];

// Create form accepts a flat subset of the spec (the rest are set on the
// stored object and edited via PATCH, so they are covered in edit mode).
const createPaths = [
  'spec.agentRef.name',
  'spec.project',
  'spec.remoteControl',
  'spec.sandbox',
  'spec.repo.url',
  'spec.repo.ref',
  'spec.instructions.name',
  'spec.instructions.key',
  ...paths.filter((p) => p.startsWith('spec.access.')),
];

export const agentSessionFieldRegistry = defineFormRegistry({
  kind: 'AgentSession',
  modes: {
    create: createPaths,
    edit: paths,
  },
});