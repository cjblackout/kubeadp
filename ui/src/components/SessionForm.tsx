import React, { useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import api, { agentHostsSessions, engineDisplayName, type AgentSession, type AgentSessionRawSpec } from '../api/client';
import { useNamespace } from '../contexts/NamespaceContext';
import { useToast } from '../contexts/ToastContext';
import { cleanSpec, SETTINGS_GROUP, runSections } from '../forms/runSections';
import { specChanges, specPatch } from '../forms/spec';
import { pruned, specFields } from '../forms/specFields';
import { errorClass, monoInputClass } from '../lib/formStyles';
import { useAccessConfirm } from './AccessFormSection';
import AgentPicker from './AgentPicker';
import type { BreadcrumbItem } from './Breadcrumbs';
import Checkbox from './Checkbox';
import { EngineTermsLink } from './EngineTermsFields';
import FormField from './FormField';
import FormShell, { countSet, openFields, type FormSectionConfig } from './FormShell';
import ModelPicker from './ModelPicker';
import NameField, { nameError } from './NameField';
import SourcePicker from './SourcePicker';

export interface SessionFormProps {
  mode: 'create' | 'edit';
  agent?: string;
  namespace?: string;
  initial?: AgentSession;
  existingNames?: string[];
  breadcrumbs?: BreadcrumbItem[];
  compact?: boolean;
  onSuccess: (session: AgentSession) => void;
  onCancel: () => void;
}

const grid = 'grid grid-cols-1 sm:grid-cols-2 gap-4';

export default function SessionForm({
  mode,
  agent: fixedAgent,
  namespace: fixedNamespace,
  initial,
  existingNames,
  breadcrumbs,
  compact = false,
  onSuccess,
  onCancel,
}: SessionFormProps) {
  const { addToast } = useToast();
  const queryClient = useQueryClient();
  const { namespace: filter, isAllNamespaces } = useNamespace();
  const isEdit = mode === 'edit';
  const stored = (initial?.rawSpec ?? {}) as AgentSessionRawSpec;
  const agentNamespace = initial?.namespace ?? fixedNamespace ?? (isAllNamespaces ? '' : filter);

  const [name, setName] = useState(initial?.name ?? '');
  const [agentKey, setAgentKey] = useState(() => {
    const known = fixedAgent ?? initial?.agentName ?? stored.agentRef?.name;
    return known ? `${agentNamespace}/${known}` : '';
  });
  const [namespace, agentName = ''] = agentKey ? agentKey.split('/') : [agentNamespace];
  const [spec, setSpec] = useState<AgentSessionRawSpec>(() => ({
    acceptTerms: true,
    sandbox: true,
    ...stored,
    displayName: stored.displayName ?? initial?.displayName ?? '',
    access: stored.access ?? initial?.access,
  }));
  const [original] = useState(spec);
  const [showValidation, setShowValidation] = useState(false);
  const { requestConfirm: confirmAccess, accessConfirmDialog } = useAccessConfirm();

  const { data: agent } = useQuery({
    queryKey: ['agent', namespace, agentName],
    queryFn: () => api.getAgent(namespace, agentName),
    enabled: !!namespace && !!agentName,
  });
  const engine = agent?.engine ?? initial?.engine;
  const wrongAgent = agent ? !agentHostsSessions(agent) : false;

  const clean = (s: AgentSessionRawSpec): AgentSessionRawSpec => {
    const cleaned = cleanSpec(s);
    const { hindsight, claudeArgs, ...rest } = cleaned;
    return {
      ...rest,
      agentRef: { name: agentName },
      displayName: (s.displayName ?? '').trim(),
      model: (s.model ?? '').trim(),
      remoteControl: engine === 'opencode' ? undefined : s.remoteControl,
      claudeArgs: claudeArgs?.map((a) => a.trim()).filter(Boolean),
      hindsight: pruned(hindsight),
      suspended: s.suspended,
    };
  };
  const changes = isEdit ? specChanges(clean(original), clean(spec)) : [];

  const message = (err: Error & { status?: number }) =>
    isEdit && err.status === 409
      ? 'The session was modified by another user. Reload the page and repeat the change.'
      : err.message || 'The session could not be saved.';

  const mutation = useMutation({
    mutationFn: () =>
      initial
        ? api.patchAgentSession(initial.namespace, initial.name, {
            generation: initial.generation,
            spec: specPatch(clean(original), clean(spec)),
          })
        : api.createAgentSession(namespace, {
            name: name.trim(),
            displayName: (spec.displayName ?? '').trim(),
            agentName,
            spec: clean(spec),
          }),
    onSuccess: (saved) => {
      for (const key of ['agentsessions', 'agentsession', 'agent-sessions']) {
        queryClient.invalidateQueries({ queryKey: [key] });
      }
      addToast(`Session "${saved.displayName || saved.name}" ${isEdit ? 'updated' : 'created'}`, 'success');
      onSuccess(saved);
    },
    onError: (err: Error) => addToast(message(err), 'error'),
  });

  const errors: Record<string, string> = {};
  if (!isEdit && !(spec.displayName ?? '').trim()) errors.displayName = 'Display name is required.';
  if (!isEdit && nameError(name)) errors.name = nameError(name)!;
  if (!isEdit && name.trim() && existingNames?.includes(name.trim())) {
    errors.name = `A session named "${name.trim()}" already exists on this agent.`;
  }
  if (!agentName) errors.agent = 'Agent is required.';
  if (!spec.project) errors.project = 'Project is required.';
  if (!(spec.model ?? '').trim()) errors.model = 'Model is required.';
  if (!spec.acceptTerms) errors.acceptTerms = 'A session starts only with accepted terms.';
  const shown: Record<string, string> = showValidation ? errors : {};

  const handleSubmit = (e: React.FormEvent) => {
    e.preventDefault();
    setShowValidation(true);
    if (Object.keys(errors).length > 0) return;
    confirmAccess(spec.access ?? {}, namespace, initial?.access, () => mutation.mutate());
  };

  const f = specFields({ spec, onChange: setSpec, namespace, idPrefix: 'session-' });
  const inputs = runSections({
    spec,
    onChange: setSpec,
    namespace,
    noun: 'session',
    idPrefix: 'session',
    hideGrants: !spec.sandbox,
    sandbox: {
      setCount: countSet(!spec.sandbox),
      fields: (
        <Checkbox
          id="session-sandbox"
          checked={Boolean(spec.sandbox)}
          onChange={(sandbox) => setSpec({ ...spec, sandbox })}
          label="Run in Sandbox"
          hint="When disabled, the session has access to the complete agent pod."
        />
      ),
    },
  });

  const sections: FormSectionConfig[] = [
    {
      id: 'section-session',
      title: 'Session',
      description: isEdit ? 'Name, project and model.' : 'Agent, project and model.',
      hasError: ['displayName', 'name', 'agent', 'project', 'model', 'acceptTerms'].some((k) => shown[k]),
      render: () => (
        <div className="space-y-4">
          {wrongAgent && <p role="alert" className={errorClass}>This agent does not host sessions.</p>}
          <div className={grid}>
            {isEdit ? (
              f.text({ path: 'displayName', label: 'Display Name', hint: `Name: ${initial?.name ?? ''}` })
            ) : (
              <NameField
                id="session-displayName"
                nameId="session-name"
                resource="agentsessions"
                namespace={namespace}
                agent={agentName}
                displayName={spec.displayName ?? ''}
                onDisplayNameChange={(displayName) => setSpec({ ...spec, displayName })}
                name={name}
                onNameChange={setName}
                required
                placeholder="Login refactoring"
                taken={existingNames}
                error={shown.displayName}
                nameError={shown.name}
              />
            )}
            {isEdit ? (
              <FormField
                id="session-agent"
                label="Agent"
                hint={[engine && engineDisplayName(engine), 'immutable after creation'].filter(Boolean).join(' · ')}
              >
                <input id="session-agent" type="text" value={agentName} disabled readOnly className={monoInputClass} />
              </FormField>
            ) : (
              !fixedAgent && (
                <AgentPicker
                  id="session-agent"
                  hosts="sessions"
                  namespace={agentNamespace}
                  value={agentKey}
                  onChange={(next) => {
                    setAgentKey(next);
                    if (next !== agentKey) setSpec({ ...spec, project: '', repository: '', baseBranch: '', model: '' });
                  }}
                  error={shown.agent}
                />
              )
            )}
            {isEdit ? (
              <FormField id="project" label="Project" hint="Project, context and branch are immutable after creation.">
                <input id="project" type="text" value={spec.project ?? ''} disabled readOnly className={monoInputClass} />
              </FormField>
            ) : (
              <SourcePicker
                branchId="session-branch"
                namespace={namespace}
                agent={agentName ? agent : undefined}
                value={{ project: spec.project ?? '', repository: spec.repository ?? '', branch: spec.baseBranch ?? '' }}
                onChange={({ project, repository, branch }) => setSpec({ ...spec, project, repository, baseBranch: branch })}
                projectError={shown.project}
              />
            )}
            <ModelPicker
              id="session-model"
              namespace={namespace}
              agent={agentName}
              value={spec.model ?? ''}
              onChange={(model) => setSpec({ ...spec, model })}
              error={shown.model}
            />
          </div>
          <div>
            <div className="flex flex-wrap items-center gap-x-4 gap-y-1">
              <Checkbox
                id="session-acceptTerms"
                checked={Boolean(spec.acceptTerms)}
                onChange={(acceptTerms) => setSpec({ ...spec, acceptTerms })}
                label={<>Accept Terms of Service <span className="text-red-500">*</span></>}
              />
              <EngineTermsLink engine={engine} />
            </div>
            {shown.acceptTerms && <p className={errorClass}>{shown.acceptTerms}</p>}
          </div>
        </div>
      ),
    },
    inputs.contexts,
    inputs.instructions,
    inputs.skills,
    inputs.mcpServers,
    inputs.credentials,
    {
      id: 'section-engine',
      group: SETTINGS_GROUP,
      title: 'Engine',
      description: 'Remote control, conversation and command-line arguments.',
      setCount: f.count('remoteControl', 'remoteName', 'sessionId', 'claudeArgs'),
      render: () => (
        <div className="space-y-4">
          <div className={grid}>
            {engine !== 'opencode' && f.onOff({ path: 'remoteControl', label: 'Remote Control', hint: 'Makes the session available in the app of the engine.', default: 'On' })}
            {f.text({ path: 'remoteName', label: 'Remote Control Name', hint: 'Name in the app. Not supported by Antigravity. Default: agent and session name.' })}
            {f.code({ path: 'sessionId', label: 'Conversation ID', hint: 'ID of an existing engine conversation to continue.', placeholder: '123e4567-e89b-12d3-a456-426614174000' })}
          </div>
          {f.list({ path: 'claudeArgs', label: 'Command-Line Arguments', hint: 'Additional arguments for the engine command.', placeholder: '--verbose', addLabel: 'Add Option' })}
        </div>
      ),
    },
    inputs.sandbox,
    {
      id: 'section-hindsight',
      group: SETTINGS_GROUP,
      title: 'Memory',
      description: 'Memory recall and retention in the memory bank of the project.',
      setCount: f.count('hindsight.enabled', 'hindsight.autoRetain', 'hindsight.turnSync', 'hindsight.tag'),
      render: () => (
        <div className={grid}>
          {f.onOff({ path: 'hindsight.enabled', label: 'Memory', default: 'inherited from project' })}
          {f.get('hindsight.enabled') !== false && (
            <>
              {f.onOff({ path: 'hindsight.turnSync', label: 'Save After Each Turn', hint: 'Saves at most once every 10 minutes while the session runs.', default: 'inherited from project' })}
              {f.onOff({ path: 'hindsight.autoRetain', label: 'Save at Session End', hint: 'Saves the turns that were not saved before. Default: the value of Save After Each Turn.', default: 'inherited from project' })}
              {f.code({ path: 'hindsight.tag', label: 'Tag', hint: 'Assigned to saved entries. Default: the tag of the project.' })}
            </>
          )}
        </div>
      ),
    },
    {
      id: 'section-lifecycle',
      group: SETTINGS_GROUP,
      title: 'Lifecycle',
      description: 'Suspension and restart behaviour.',
      setCount: f.count('suspended', 'readinessPollSecs', 'hangTimeoutSecs', 'killGraceSecs', 'maxCrashes', 'crashWindowSecs', 'failedCooldownSecs'),
      render: () => (
        <div className="space-y-4">
          {f.check({ path: 'suspended', label: isEdit ? 'Suspended' : 'Create Suspended', hint: 'The session is not started until it is resumed.' })}
          <div className={grid}>
            {f.number({ path: 'maxCrashes', label: 'Crash Limit', hint: 'Crashes until the session fails. 0: unlimited.', min: 0, placeholder: 5 })}
            {f.duration({ path: 'crashWindowSecs', label: 'Counted Within', hint: 'Time window for counting crashes.', base: 'seconds', default: '60' })}
            {f.duration({ path: 'failedCooldownSecs', label: 'Failure Cooldown', hint: 'Time until a failed session is restarted.', base: 'seconds', default: '300' })}
            {f.duration({ path: 'hangTimeoutSecs', label: 'Output Timeout', hint: 'Restarts a session without output. 0: disabled.', base: 'seconds', default: '0' })}
            {f.duration({ path: 'killGraceSecs', label: 'Termination Grace Period', hint: 'Time to exit before the engine is killed.', base: 'seconds', default: '5' })}
            {f.duration({ path: 'readinessPollSecs', label: 'Sign-In Check Interval', hint: 'Interval until the engine is signed in.', base: 'seconds', default: '5' })}
          </div>
        </div>
      ),
    },
    inputs.access,
  ];

  return (
    <>
      <FormShell
        kind="session"
        mode={mode}
        title={isEdit ? `Edit ${spec.displayName || initial?.name || 'Session'}` : 'New Session'}
        subtitle={
          isEdit
            ? 'Changes to the model, context or command-line arguments restart the session.'
            : fixedAgent
              ? `Interactive terminal on agent ${fixedAgent}.`
              : 'Interactive terminal on an agent.'
        }
        breadcrumbs={breadcrumbs}
        sections={sections}
        onSubmit={handleSubmit}
        onCancel={onCancel}
        submitLabel={isEdit ? 'Save Changes' : 'Create'}
        isSubmitting={mutation.isPending}
        submitDisabled={wrongAgent}
        isDirty={isEdit ? changes.length > 0 : !!(spec.displayName || name)}
        changes={changes}
        open={openFields(errors, {
          displayName: ['session-displayName', 'Display Name'],
          name: ['session-name', 'Name'],
          agent: ['session-agent', 'Agent'],
          project: ['project', 'Project'],
          model: ['session-model', 'Model'],
          acceptTerms: ['session-acceptTerms', 'Terms of Service'],
        })}
        formError={mutation.error ? message(mutation.error) : null}
        compact={compact}
      />
      {accessConfirmDialog}
    </>
  );
}
