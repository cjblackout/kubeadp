import React, { useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import api, {
  agentHostsSessions,
  engineDisplayName,
  type AgentSession,
  type AgentSessionRawSpec,
} from '../api/client';
import { useNamespace } from '../contexts/NamespaceContext';
import { useToast } from '../contexts/ToastContext';
import { filled, list, number, specChanges, specPatch, text } from '../forms/spec';
import { errorClass, inputClass, invalidClass, monoInputClass } from '../lib/formStyles';
import { useAccessConfirm } from './AccessFormSection';
import AgentPicker from './AgentPicker';
import type { BreadcrumbItem } from './Breadcrumbs';
import Checkbox from './Checkbox';
import DurationInput from './DurationInput';
import { EngineTermsLink } from './EngineTermsFields';
import FormField from './FormField';
import FormShell, { countSet, openFields, type FormSectionConfig } from './FormShell';
import ListEditor from './ListEditor';
import ModelPicker from './ModelPicker';
import NameField, { nameError } from './NameField';
import ProjectPicker from './ProjectPicker';
import ReferencePicker from './ReferencePicker';
import { INPUT_GROUP, SETTINGS_GROUP, runInputSections, runInputsFromSpec, runInputsToSpec } from './RunInputs';
import TriSelect, { boolToTri, triToBool, type TriValue } from './TriSelect';

export interface SessionFormProps {
  mode: 'create' | 'edit';
  /** When provided, the session is bound to this agent and the form does not ask for one. */
  agent?: string;
  /** Offer only the agents of this namespace; defaults to the namespace filter. */
  namespace?: string;
  initial?: AgentSession;
  /** Names of the sessions that already exist on the agent. */
  existingNames?: string[];
  breadcrumbs?: BreadcrumbItem[];
  compact?: boolean;
  onSuccess: (session: AgentSession) => void;
  onCancel: () => void;
}

const gridClass = 'grid grid-cols-1 sm:grid-cols-2 gap-4';
const str = (value: number | undefined) => (value == null ? '' : String(value));

/** The fields of the form, seeded from the stored spec. */
function sessionState(spec: AgentSessionRawSpec, initial?: AgentSession) {
  const memory = spec.hindsight ?? {};
  return {
    displayName: spec.displayName ?? initial?.displayName ?? '',
    project: spec.project ?? '',
    model: spec.model ?? '',
    acceptTerms: spec.acceptTerms ?? true,
    sandbox: spec.sandbox ?? true,
    // Tri-state, so a session that never set it stays unset when it is saved.
    remoteControl: boolToTri(spec.remoteControl) as TriValue,
    remoteName: spec.remoteName ?? '',
    sessionId: spec.sessionId ?? '',
    engineArgs: spec.claudeArgs ?? [],
    repoURL: spec.repo?.url ?? '',
    repoRef: spec.repo?.ref ?? '',
    repoSecret: spec.repo?.secretRef?.name ?? '',
    memory: boolToTri(memory.enabled) as TriValue,
    memoryAutoRetain: boolToTri(memory.autoRetain) as TriValue,
    memoryTurnSync: boolToTri(memory.turnSync) as TriValue,
    memoryTag: memory.tag ?? '',
    readinessPollSecs: str(spec.readinessPollSecs),
    hangTimeoutSecs: str(spec.hangTimeoutSecs),
    killGraceSecs: str(spec.killGraceSecs),
    maxCrashes: str(spec.maxCrashes),
    crashWindowSecs: str(spec.crashWindowSecs),
    failedCooldownSecs: str(spec.failedCooldownSecs),
    suspended: spec.suspended ?? false,
    inputs: runInputsFromSpec({ ...spec, access: spec.access ?? initial?.access }),
  };
}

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
  const [state, setState] = useState(() => sessionState(stored, initial));
  const set = (part: Partial<typeof state>) => setState((s) => ({ ...s, ...part }));
  const [showValidation, setShowValidation] = useState(false);
  const { requestConfirm: confirmAccess, accessConfirmDialog } = useAccessConfirm();

  const { data: agent } = useQuery({
    queryKey: ['agent', namespace, agentName],
    queryFn: () => api.getAgent(namespace, agentName),
    enabled: !!namespace && !!agentName,
  });
  const engine = agent?.engine ?? initial?.engine;
  const wrongAgent = agent ? !agentHostsSessions(agent) : false;

  // The stored spec is carried along in every field so that editing one field
  // never drops its neighbours. Only what changed reaches the server.
  const buildSpec = (): AgentSessionRawSpec => ({
    ...stored,
    ...runInputsToSpec(state.inputs),
    agentRef: { name: agentName },
    project: state.project,
    model: state.model.trim(),
    acceptTerms: state.acceptTerms,
    displayName: state.displayName.trim(),
    sandbox: state.sandbox,
    remoteControl: engine === 'opencode' ? undefined : triToBool(state.remoteControl),
    remoteName: text(state.remoteName),
    sessionId: text(state.sessionId),
    claudeArgs: list(state.engineArgs.map((a) => a.trim()).filter(Boolean)),
    repo: text(state.repoURL)
      ? {
          ...stored.repo,
          url: state.repoURL.trim(),
          ref: text(state.repoRef),
          secretRef: text(state.repoSecret) ? { name: state.repoSecret.trim() } : undefined,
        }
      : undefined,
    hindsight: filled({
      ...stored.hindsight,
      enabled: triToBool(state.memory),
      tag: text(state.memoryTag),
      autoRetain: triToBool(state.memoryAutoRetain),
      turnSync: triToBool(state.memoryTurnSync),
    }),
    readinessPollSecs: number(state.readinessPollSecs),
    hangTimeoutSecs: number(state.hangTimeoutSecs),
    killGraceSecs: number(state.killGraceSecs),
    maxCrashes: number(state.maxCrashes),
    crashWindowSecs: number(state.crashWindowSecs),
    failedCooldownSecs: number(state.failedCooldownSecs),
    suspended: state.suspended,
  });
  const [original] = useState(buildSpec);
  const changes = isEdit ? specChanges(original, buildSpec()) : [];

  const mutation = useMutation({
    mutationFn: () =>
      initial
        ? api.patchAgentSession(initial.namespace, initial.name, {
            generation: initial.generation,
            spec: specPatch(original, buildSpec()),
          })
        : api.createAgentSession(namespace, {
            name: name.trim(),
            displayName: state.displayName.trim(),
            agentName,
            spec: buildSpec(),
          }),
    onSuccess: (saved) => {
      queryClient.invalidateQueries({ queryKey: ['agentsessions'] });
      queryClient.invalidateQueries({ queryKey: ['agentsession'] });
      queryClient.invalidateQueries({ queryKey: ['agent-sessions'] });
      addToast(`Session "${saved.name}" ${isEdit ? 'updated' : 'created'}`, 'success');
      onSuccess(saved);
    },
    onError: (err: Error) => addToast(message(err), 'error'),
  });
  const message = (err: Error & { status?: number }) =>
    isEdit && err.status === 409
      ? 'The session was modified by another user. Reload the page and repeat the change.'
      : err.message || 'The session could not be saved.';

  const errors: Record<string, string> = {};
  if (!isEdit && !state.displayName.trim()) errors.displayName = 'Display name is required.';
  if (!isEdit && nameError(name)) errors.name = nameError(name)!;
  if (!isEdit && name.trim() && existingNames?.includes(name.trim())) {
    errors.name = `A session named "${name.trim()}" already exists on this agent.`;
  }
  if (!agentName) errors.agent = 'Agent is required.';
  if (!state.project) errors.project = 'Project is required.';
  if (!state.model.trim()) errors.model = 'Model is required.';
  if (!state.acceptTerms) errors.acceptTerms = 'A session starts only with accepted terms.';
  const shown: Record<string, string> = showValidation ? errors : {};

  const handleSubmit = (e: React.FormEvent) => {
    e.preventDefault();
    setShowValidation(true);
    if (Object.keys(errors).length > 0) return;
    confirmAccess(state.inputs.access, namespace, initial?.access, () => mutation.mutate());
  };

  const seconds = (
    key: 'readinessPollSecs' | 'hangTimeoutSecs' | 'killGraceSecs' | 'crashWindowSecs' | 'failedCooldownSecs',
    label: string,
    hint: string,
    defaultValue: string,
  ) => (
    <FormField id={`session-${key}`} label={label} hint={hint}>
      <DurationInput
        id={`session-${key}`}
        label={label}
        base="seconds"
        value={state[key]}
        onChange={(next) => set({ [key]: next })}
        defaultValue={defaultValue}
      />
    </FormField>
  );

  const inputs = runInputSections({
    value: state.inputs,
    onChange: (next) => set({ inputs: next }),
    namespace,
    noun: 'session',
    idPrefix: 'session',
    hideGrants: !state.sandbox,
    sandbox: {
      setCount: countSet(!state.sandbox),
      fields: (
        <Checkbox
          id="session-sandbox"
          checked={state.sandbox}
          onChange={(sandbox) => set({ sandbox })}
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
          {wrongAgent && (
            <p role="alert" className={errorClass}>
              This agent does not host sessions.
            </p>
          )}
          <div className={gridClass}>
            {isEdit ? (
              <FormField id="session-display-name" label="Display Name" hint={`Name: ${initial?.name ?? ''}`}>
                <input
                  id="session-display-name"
                  type="text"
                  value={state.displayName}
                  onChange={(e) => set({ displayName: e.target.value })}
                  className={inputClass}
                />
              </FormField>
            ) : (
              <NameField
                id="session-display-name"
                nameId="session-name"
                resource="agentsessions"
                namespace={namespace}
                agent={agentName}
                displayName={state.displayName}
                onDisplayNameChange={(displayName) => set({ displayName })}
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
                    // Projects and models belong to the agent.
                    if (next !== agentKey) set({ project: '', model: '' });
                  }}
                  error={shown.agent}
                />
              )
            )}
            <ProjectPicker
              namespace={namespace}
              agent={agentName ? agent : undefined}
              project={state.project}
              onProjectChange={(project) => set({ project })}
              projectError={shown.project}
            />
            <ModelPicker
              id="session-model"
              namespace={namespace}
              agent={agentName}
              value={state.model}
              onChange={(model) => set({ model })}
              error={shown.model}
            />
          </div>
          <div>
            <div className="flex flex-wrap items-center gap-x-4 gap-y-1">
              <Checkbox
                id="session-accept-terms"
                checked={state.acceptTerms}
                onChange={(acceptTerms) => set({ acceptTerms })}
                label={
                  <>
                    Accept Terms of Service <span className="text-red-500">*</span>
                  </>
                }
              />
              <EngineTermsLink engine={engine} />
            </div>
            {shown.acceptTerms && <p className={errorClass}>{shown.acceptTerms}</p>}
          </div>
        </div>
      ),
    },
    {
      id: 'section-repository',
      group: INPUT_GROUP,
      title: 'Repository',
      description: 'Dedicated repository clone of the session.',
      setCount: countSet(state.repoURL),
      render: () => (
        <div className="space-y-4">
          <FormField id="session-repo-url" label="URL" hint="Default: the workspace of the project.">
            <input
              id="session-repo-url"
              type="text"
              value={state.repoURL}
              onChange={(e) => set({ repoURL: e.target.value })}
              placeholder="https://github.com/example/repo.git"
              className={monoInputClass}
            />
          </FormField>
          {state.repoURL.trim() && (
            <div className={gridClass}>
              <FormField id="session-repo-ref" label="Branch or Tag" hint="Default: the default branch of the repository.">
                <input
                  id="session-repo-ref"
                  type="text"
                  value={state.repoRef}
                  onChange={(e) => set({ repoRef: e.target.value })}
                  placeholder="main"
                  className={monoInputClass}
                />
              </FormField>
              <FormField id="session-repo-secret" label="Credential" hint="Secret with the key password for private repositories.">
                <ReferencePicker
                  id="session-repo-secret"
                  kind="secret"
                  namespace={namespace}
                  value={state.repoSecret}
                  onChange={(repoSecret) => set({ repoSecret })}
                  includeEmpty
                  allowCustom
                />
              </FormField>
            </div>
          )}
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
      setCount: countSet(state.remoteControl, state.remoteName, state.sessionId, state.engineArgs),
      render: () => (
        <div className="space-y-4">
          <div className={gridClass}>
            {engine !== 'opencode' && (
              <TriSelect
                id="session-remote-control"
                value={state.remoteControl}
                onChange={(remoteControl) => set({ remoteControl })}
                label="Remote Control"
                hint="Makes the session available in the app of the engine."
                effectiveDefault="On"
              />
            )}
            <FormField
              id="session-remote-name"
              label="Remote Control Name"
              hint="Name in the app. Not supported by Antigravity. Default: agent and session name."
            >
              <input
                id="session-remote-name"
                type="text"
                value={state.remoteName}
                onChange={(e) => set({ remoteName: e.target.value })}
                className={inputClass}
              />
            </FormField>
            <FormField id="session-session-id" label="Conversation ID" hint="ID of an existing engine conversation to continue.">
              <input
                id="session-session-id"
                type="text"
                value={state.sessionId}
                onChange={(e) => set({ sessionId: e.target.value })}
                placeholder="123e4567-e89b-12d3-a456-426614174000"
                className={monoInputClass}
              />
            </FormField>
          </div>
          <FormField id="session-engine-args" label="Command-Line Arguments" hint="Additional arguments for the engine command.">
            <ListEditor
              id="session-engine-args"
              values={state.engineArgs}
              onChange={(engineArgs) => set({ engineArgs })}
              placeholder="--verbose"
              addLabel="Add Option"
              mono
            />
          </FormField>
        </div>
      ),
    },
    inputs.sandbox,
    {
      id: 'section-hindsight',
      group: SETTINGS_GROUP,
      title: 'Memory',
      description: 'Memory recall and retention in the memory bank of the project.',
      setCount: countSet(state.memory, state.memoryAutoRetain, state.memoryTurnSync, state.memoryTag),
      render: () => (
        <div className={gridClass}>
          <TriSelect
            id="session-hindsight-enabled"
            value={state.memory}
            onChange={(memory) => set({ memory })}
            label="Memory"
            effectiveDefault="inherited from project"
          />
          {state.memory !== 'false' && (
            <>
              <TriSelect
                id="session-hindsight-turnsync"
                value={state.memoryTurnSync}
                onChange={(memoryTurnSync) => set({ memoryTurnSync })}
                label="Save After Each Turn"
                hint="Retains the memory of sessions that end unexpectedly."
                effectiveDefault="inherited from project"
              />
              <TriSelect
                id="session-hindsight-autoretain"
                value={state.memoryAutoRetain}
                onChange={(memoryAutoRetain) => set({ memoryAutoRetain })}
                label="Automatic Retention"
                hint="When disabled, only entries saved explicitly by the agent are stored."
                effectiveDefault="inherited from project"
              />
              <FormField id="session-hindsight-tag" label="Tag" hint="Assigned to saved entries. Default: the tag of the project.">
                <input
                  id="session-hindsight-tag"
                  type="text"
                  value={state.memoryTag}
                  onChange={(e) => set({ memoryTag: e.target.value })}
                  className={monoInputClass}
                />
              </FormField>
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
      setCount: countSet(
        state.suspended, state.readinessPollSecs, state.hangTimeoutSecs, state.killGraceSecs,
        state.maxCrashes, state.crashWindowSecs, state.failedCooldownSecs,
      ),
      render: () => (
        <div className="space-y-4">
          <Checkbox
            id="session-suspended"
            checked={state.suspended}
            onChange={(suspended) => set({ suspended })}
            label={isEdit ? 'Suspended' : 'Create Suspended'}
            hint="The session is not started until it is resumed."
          />
          <div className={gridClass}>
            <FormField id="session-max-crashes" label="Crash Limit" hint="Crashes until the session fails. 0: unlimited.">
              <input
                id="session-max-crashes"
                type="number"
                min={0}
                value={state.maxCrashes}
                onChange={(e) => set({ maxCrashes: e.target.value })}
                placeholder="5"
                className={inputClass}
              />
            </FormField>
            {seconds('crashWindowSecs', 'Counted Within', 'Time window for counting crashes.', '60')}
            {seconds('failedCooldownSecs', 'Failure Cooldown', 'Time until a failed session is restarted.', '300')}
            {seconds('hangTimeoutSecs', 'Output Timeout', 'Restarts a session without output. 0: disabled.', '0')}
            {seconds('killGraceSecs', 'Termination Grace Period', 'Time to exit before the engine is killed.', '5')}
            {seconds('readinessPollSecs', 'Sign-In Check Interval', 'Interval until the engine is signed in.', '5')}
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
        title={isEdit ? `Edit ${state.displayName || initial?.name || 'Session'}` : 'New Session'}
        subtitle={
          isEdit
            ? 'Changes to the model, repository or command-line arguments restart the session.'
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
        isDirty={isEdit ? changes.length > 0 : !!(state.displayName || name)}
        changes={changes}
        open={openFields(errors, {
          displayName: ['session-display-name', 'Display Name'],
          name: ['session-name', 'Name'],
          agent: ['session-agent', 'Agent'],
          project: ['project', 'Project'],
          model: ['session-model', 'Model'],
          acceptTerms: ['session-accept-terms', 'Terms of Service'],
        })}
        summary={[agentName, state.project, state.model].filter(Boolean).join(' · ')}
        formError={mutation.error ? message(mutation.error) : null}
        compact={compact}
      />
      {accessConfirmDialog}
    </>
  );
}
