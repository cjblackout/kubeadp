import React from 'react';
import Select from '../Select';
import Checkbox from '../Checkbox';
import { choices } from '../Choice';
import ListEditor from '../ListEditor';
import StructuredField from './StructuredField';
import type { K8sPodSecurityContext, K8sSecurityContext } from './types';
import { podHelpClass, podLabelClass, podMonoInputClass } from './styles';

export interface SecuritySectionProps {
  podSecurityContext: K8sPodSecurityContext | undefined;
  securityContext: K8sSecurityContext | undefined;
  onPodSecurityContextChange: (next: K8sPodSecurityContext | undefined) => void;
  onSecurityContextChange: (next: K8sSecurityContext | undefined) => void;
  schemaKind: 'Agent' | 'AgentTemplate';
  disabled?: boolean;
}

/** Linux capabilities, as Kubernetes names them. */
const CAPABILITIES = [
  'AUDIT_CONTROL', 'AUDIT_READ', 'AUDIT_WRITE', 'BLOCK_SUSPEND', 'BPF', 'CHECKPOINT_RESTORE', 'CHOWN', 'DAC_OVERRIDE',
  'DAC_READ_SEARCH', 'FOWNER', 'FSETID', 'IPC_LOCK', 'IPC_OWNER', 'KILL', 'LEASE', 'LINUX_IMMUTABLE', 'MAC_ADMIN',
  'MAC_OVERRIDE', 'MKNOD', 'NET_ADMIN', 'NET_BIND_SERVICE', 'NET_BROADCAST', 'NET_RAW', 'PERFMON', 'SETFCAP', 'SETGID',
  'SETPCAP', 'SETUID', 'SYSLOG', 'SYS_ADMIN', 'SYS_BOOT', 'SYS_CHROOT', 'SYS_MODULE', 'SYS_NICE', 'SYS_PACCT',
  'SYS_PTRACE', 'SYS_RAWIO', 'SYS_RESOURCE', 'SYS_TIME', 'SYS_TTY_CONFIG', 'WAKE_ALARM',
];

const SECCOMP_OPTIONS = [
  { value: '', label: 'Default' },
  { value: 'RuntimeDefault', label: 'Runtime Default' },
  { value: 'Localhost', label: 'Localhost' },
  { value: 'Unconfined', label: 'Unconfined' },
];

const FS_GROUP_POLICY_OPTIONS = [
  { value: '', label: 'Default' },
  { value: 'Always', label: 'Always' },
  { value: 'OnRootMismatch', label: 'On Root Mismatch' },
];

function pruneObj<T extends Record<string, unknown>>(obj: T): T | undefined {
  const next: Record<string, unknown> = {};
  for (const [k, v] of Object.entries(obj)) {
    if (v === undefined) continue;
    if (v && typeof v === 'object' && !Array.isArray(v) && Object.keys(v).length === 0) continue;
    if (Array.isArray(v) && v.length === 0) continue;
    next[k] = v;
  }
  return Object.keys(next).length > 0 ? (next as T) : undefined;
}

const POD_SC_COMMON = new Set([
  'runAsUser',
  'runAsGroup',
  'runAsNonRoot',
  'fsGroup',
  'fsGroupChangePolicy',
  'supplementalGroups',
  'seccompProfile',
]);

const CONTAINER_SC_COMMON = new Set([
  'runAsUser',
  'runAsGroup',
  'runAsNonRoot',
  'allowPrivilegeEscalation',
  'readOnlyRootFilesystem',
  'privileged',
  'capabilities',
  'seccompProfile',
]);

function pickExtra(obj: Record<string, unknown> | undefined, common: Set<string>) {
  if (!obj) return undefined;
  const out: Record<string, unknown> = {};
  for (const [k, v] of Object.entries(obj)) {
    if (!common.has(k) && v !== undefined) out[k] = v;
  }
  return Object.keys(out).length > 0 ? out : undefined;
}

export default function SecuritySection({
  podSecurityContext,
  securityContext,
  onPodSecurityContextChange,
  onSecurityContextChange,
  schemaKind,
  disabled = false,
}: SecuritySectionProps) {
  const psc = podSecurityContext || {};
  const sc = securityContext || {};

  const updatePsc = (patch: Partial<K8sPodSecurityContext>) => {
    onPodSecurityContextChange(pruneObj({ ...psc, ...patch }));
  };

  const updateSc = (patch: Partial<K8sSecurityContext>) => {
    onSecurityContextChange(pruneObj({ ...sc, ...patch }));
  };

  const pscExtra = pickExtra(podSecurityContext, POD_SC_COMMON);
  const scExtra = pickExtra(securityContext, CONTAINER_SC_COMMON);

  return (
    <div className="space-y-6">
      <div className="space-y-3">
        <div>
          <h4 className="text-xs font-display font-semibold text-stone-700">
            Pod Security Context
          </h4>
          <p className={podHelpClass}>
            Applies to all containers in the agent pod.
          </p>
        </div>

        <div className="grid grid-cols-1 sm:grid-cols-3 gap-3">
          <div>
            <label htmlFor="psc-run-as-user" className={podLabelClass}>Run as User</label>
            <input
              id="psc-run-as-user"
              type="number"
              min="0"
              value={psc.runAsUser ?? ''}
              disabled={disabled}
              placeholder="1000"
              onChange={(e) =>
                updatePsc({ runAsUser: e.target.value ? Number(e.target.value) : undefined })
              }
              className={podMonoInputClass}
            />
          </div>
          <div>
            <label htmlFor="psc-run-as-group" className={podLabelClass}>Run as Group</label>
            <input
              id="psc-run-as-group"
              type="number"
              min="0"
              value={psc.runAsGroup ?? ''}
              disabled={disabled}
              placeholder="1000"
              onChange={(e) =>
                updatePsc({ runAsGroup: e.target.value ? Number(e.target.value) : undefined })
              }
              className={podMonoInputClass}
            />
          </div>
          <div>
            <label htmlFor="psc-fs-group" className={podLabelClass}>FS Group</label>
            <input
              id="psc-fs-group"
              type="number"
              min="0"
              value={psc.fsGroup ?? ''}
              disabled={disabled}
              placeholder="1000"
              onChange={(e) =>
                updatePsc({ fsGroup: e.target.value ? Number(e.target.value) : undefined })
              }
              className={podMonoInputClass}
            />
          </div>
        </div>

        <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
          <div>
            <label className={podLabelClass}>FS Group Change Policy</label>
            <Select
              value={psc.fsGroupChangePolicy || ''}
              onChange={(v) => updatePsc({ fsGroupChangePolicy: v || undefined })}
              options={FS_GROUP_POLICY_OPTIONS}
              disabled={disabled}
              aria-label="FS Group Change Policy"
            />
          </div>
          <div>
            <label className={podLabelClass}>Seccomp Profile</label>
            <Select
              value={psc.seccompProfile?.type || ''}
              onChange={(type) =>
                updatePsc({
                  seccompProfile: type
                    ? { ...psc.seccompProfile, type }
                    : undefined,
                })
              }
              options={SECCOMP_OPTIONS}
              disabled={disabled}
              aria-label="Pod Seccomp Profile"
            />
          </div>
        </div>

        {psc.seccompProfile?.type === 'Localhost' && (
          <div>
            <label className={podLabelClass}>Localhost Seccomp Profile Path</label>
            <input
              type="text"
              value={psc.seccompProfile?.localhostProfile || ''}
              disabled={disabled}
              placeholder="profiles/audit.json"
              onChange={(e) =>
                updatePsc({
                  seccompProfile: {
                    ...psc.seccompProfile,
                    localhostProfile: e.target.value || undefined,
                  },
                })
              }
              className={podMonoInputClass}
            />
          </div>
        )}

        <Checkbox
          label="Run as Non-Root"
          hint="Require containers in the pod to run with a non-zero user ID."
          checked={Boolean(psc.runAsNonRoot)}
          disabled={disabled}
          onChange={(checked) => updatePsc({ runAsNonRoot: checked || undefined })}
        />

        <div>
          <span className={podLabelClass}>Supplemental Groups</span>
          <ListEditor
            values={(psc.supplementalGroups || []).map(String)}
            onChange={(list) => {
              const parsed = list.map((s) => Number(s)).filter((n) => Number.isInteger(n) && n >= 0);
              updatePsc({ supplementalGroups: parsed.length > 0 ? parsed : undefined });
            }}
            placeholder="2000"
            addLabel="Add Group ID"
            mono
          />
        </div>

        <StructuredField
          label="Additional Pod Security Fields"
          description="Optional YAML for SELinux options, sysctls, appArmorProfile, or Windows options."
          schemaKind={schemaKind}
          schemaPath={['podSpec', 'podSecurityContext']}
          value={pscExtra}
          onChange={(next) => {
            const base: Record<string, unknown> = {};
            for (const k of POD_SC_COMMON) {
              if (psc[k] !== undefined) base[k] = psc[k];
            }
            if (next && typeof next === 'object') {
              Object.assign(base, next);
            }
            onPodSecurityContextChange(pruneObj(base as K8sPodSecurityContext));
          }}
          example={`sysctls:\n  - name: net.core.somaxconn\n    value: "1024"`}
          minHeight="84px"
          disabled={disabled}
        />
      </div>

      <div className="border-t border-stone-200 pt-5 space-y-3">
        <div>
          <h4 className="text-xs font-display font-semibold text-stone-700">
            Container Security Context
          </h4>
          <p className={podHelpClass}>
            Applies to the agent container. Default: the restricted profile.
          </p>
        </div>

        <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
          <div>
            <label htmlFor="sc-run-as-user" className={podLabelClass}>Run as User</label>
            <input
              id="sc-run-as-user"
              type="number"
              min="0"
              value={sc.runAsUser ?? ''}
              disabled={disabled}
              placeholder="1000"
              onChange={(e) =>
                updateSc({ runAsUser: e.target.value ? Number(e.target.value) : undefined })
              }
              className={podMonoInputClass}
            />
          </div>
          <div>
            <label htmlFor="sc-run-as-group" className={podLabelClass}>Run as Group</label>
            <input
              id="sc-run-as-group"
              type="number"
              min="0"
              value={sc.runAsGroup ?? ''}
              disabled={disabled}
              placeholder="1000"
              onChange={(e) =>
                updateSc({ runAsGroup: e.target.value ? Number(e.target.value) : undefined })
              }
              className={podMonoInputClass}
            />
          </div>
        </div>

        <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
          <Checkbox
            label="Run as Non-Root"
            checked={Boolean(sc.runAsNonRoot)}
            disabled={disabled}
            onChange={(checked) => updateSc({ runAsNonRoot: checked || undefined })}
          />
          <Checkbox
            label="Read-Only Root Filesystem"
            checked={Boolean(sc.readOnlyRootFilesystem)}
            disabled={disabled}
            onChange={(checked) => updateSc({ readOnlyRootFilesystem: checked || undefined })}
          />
          <Checkbox
            label="Allow Privilege Escalation"
            checked={Boolean(sc.allowPrivilegeEscalation)}
            disabled={disabled}
            onChange={(checked) => updateSc({ allowPrivilegeEscalation: checked || undefined })}
          />
          <Checkbox
            label="Privileged"
            hint="Required only for privileged Docker-in-Docker workloads."
            checked={Boolean(sc.privileged)}
            disabled={disabled}
            onChange={(checked) => updateSc({ privileged: checked || undefined })}
          />
        </div>

        <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
          <div>
            <span className={podLabelClass}>Drop Capabilities</span>
            <ListEditor
              values={sc.capabilities?.drop || []}
              onChange={(drop) =>
                updateSc({
                  capabilities: pruneObj({ ...sc.capabilities, drop: drop.length > 0 ? drop : undefined }),
                })
              }
              options={choices(['ALL', ...CAPABILITIES])}
              placeholder="ALL"
              addLabel="Add Capability"
              mono
            />
          </div>
          <div>
            <span className={podLabelClass}>Add Capabilities</span>
            <ListEditor
              values={sc.capabilities?.add || []}
              onChange={(add) =>
                updateSc({
                  capabilities: pruneObj({ ...sc.capabilities, add: add.length > 0 ? add : undefined }),
                })
              }
              options={choices(CAPABILITIES)}
              placeholder="NET_BIND_SERVICE"
              addLabel="Add Capability"
              mono
            />
          </div>
        </div>

        <div>
          <label className={podLabelClass}>Seccomp Profile</label>
          <Select
            value={sc.seccompProfile?.type || ''}
            onChange={(type) =>
              updateSc({
                seccompProfile: type
                  ? { ...sc.seccompProfile, type }
                  : undefined,
              })
            }
            options={SECCOMP_OPTIONS}
            disabled={disabled}
            aria-label="Container Seccomp Profile"
          />
        </div>

        <StructuredField
          label="Additional Container Security Fields"
          description="Optional YAML for SELinux options, procMount, or Windows options."
          schemaKind={schemaKind}
          schemaPath={['podSpec', 'securityContext']}
          value={scExtra}
          onChange={(next) => {
            const base: Record<string, unknown> = {};
            for (const k of CONTAINER_SC_COMMON) {
              if (sc[k] !== undefined) base[k] = sc[k];
            }
            if (next && typeof next === 'object') {
              Object.assign(base, next);
            }
            onSecurityContextChange(pruneObj(base as K8sSecurityContext));
          }}
          example={`procMount: Default`}
          minHeight="84px"
          disabled={disabled}
        />
      </div>
    </div>
  );
}
