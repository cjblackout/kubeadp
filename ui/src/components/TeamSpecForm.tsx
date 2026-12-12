import React from 'react';
import { TeamSpec } from '../api/client';
import CollapsibleSection from './CollapsibleSection';
import Select from './Select';
import Checkbox from './Checkbox';
import { inputClass, labelClass } from './ProjectSpecForm';

export function validateTeamSpec(spec: TeamSpec): string[] {
  const errors: string[] = [];

  if (spec.a2a?.maxMessageBytes !== undefined && spec.a2a.maxMessageBytes < 1) {
    errors.push('A2A max message bytes must be at least 1');
  }
  if (spec.a2a?.rateLimit?.requestsPerMinute !== undefined && spec.a2a.rateLimit.requestsPerMinute < 1) {
    errors.push('A2A requests per minute must be at least 1');
  }
  if (spec.a2a?.rateLimit?.burst !== undefined && spec.a2a.rateLimit.burst < 1) {
    errors.push('A2A rate limit burst must be at least 1');
  }
  if (spec.defaults?.maxConcurrentJobs !== undefined && spec.defaults.maxConcurrentJobs < 1) {
    errors.push('Max concurrent jobs must be at least 1');
  }

  (spec.defaults?.sandbox?.roPaths || []).forEach((p) => {
    if (!p.startsWith('/') || p.includes('..')) {
      errors.push(`Sandbox read-only path "${p}" must be an absolute path without ".."`);
    }
  });

  const checkWindow = (label: string, w?: { minRemainingPercent?: number; reservePercent?: number }) => {
    if (!w) return;
    if (w.minRemainingPercent !== undefined && (w.minRemainingPercent < 0 || w.minRemainingPercent > 100)) {
      errors.push(`${label} min remaining percent must be between 0 and 100`);
    }
    if (w.reservePercent !== undefined && (w.reservePercent < 0 || w.reservePercent > 100)) {
      errors.push(`${label} reserve percent must be between 0 and 100`);
    }
  };
  checkWindow('Five-hour quota', spec.defaults?.quota?.fiveHour);
  checkWindow('Weekly quota', spec.defaults?.quota?.weekly);

  return errors;
}

export function cleanTeamSpec(spec: TeamSpec): TeamSpec {
  const out: TeamSpec = {};
  if (spec.displayName?.trim()) out.displayName = spec.displayName.trim();
  if (spec.description?.trim()) out.description = spec.description.trim();
  if (spec.suspend) out.suspend = true;

  if (spec.a2a) {
    const a2a: NonNullable<TeamSpec['a2a']> = {};
    if (spec.a2a.enabled !== undefined) a2a.enabled = spec.a2a.enabled;
    if (spec.a2a.maxMessageBytes !== undefined) a2a.maxMessageBytes = spec.a2a.maxMessageBytes;
    if (
      spec.a2a.rateLimit &&
      (spec.a2a.rateLimit.requestsPerMinute !== undefined || spec.a2a.rateLimit.burst !== undefined)
    ) {
      a2a.rateLimit = {
        ...(spec.a2a.rateLimit.requestsPerMinute !== undefined
          ? { requestsPerMinute: spec.a2a.rateLimit.requestsPerMinute }
          : {}),
        ...(spec.a2a.rateLimit.burst !== undefined ? { burst: spec.a2a.rateLimit.burst } : {}),
      };
    }
    if (Object.keys(a2a).length > 0) out.a2a = a2a;
  }

  if (spec.defaults) {
    const defs: NonNullable<TeamSpec['defaults']> = {};
    if (spec.defaults.templateRef?.name?.trim()) {
      defs.templateRef = { name: spec.defaults.templateRef.name.trim() };
    }
    if (spec.defaults.projects && spec.defaults.projects.length > 0) {
      defs.projects = spec.defaults.projects;
    }
    if (spec.defaults.engine?.trim()) {
      defs.engine = spec.defaults.engine.trim();
    }
    if (spec.defaults.maxConcurrentJobs !== undefined) {
      defs.maxConcurrentJobs = spec.defaults.maxConcurrentJobs;
    }
    const roPaths = (spec.defaults.sandbox?.roPaths || []).filter(Boolean);
    const envAllow = (spec.defaults.sandbox?.envAllow || []).filter(Boolean);
    if (roPaths.length > 0 || envAllow.length > 0) {
      defs.sandbox = {
        ...(roPaths.length > 0 ? { roPaths } : {}),
        ...(envAllow.length > 0 ? { envAllow } : {}),
      };
    }
    const fiveHour = spec.defaults.quota?.fiveHour;
    const weekly = spec.defaults.quota?.weekly;
    const hasFive =
      fiveHour &&
      (fiveHour.minRemainingPercent !== undefined || fiveHour.reservePercent !== undefined);
    const hasWeekly =
      weekly &&
      (weekly.minRemainingPercent !== undefined ||
        weekly.reservePercent !== undefined ||
        weekly.pacing);
    if (hasFive || hasWeekly) {
      defs.quota = {
        ...(hasFive ? { fiveHour } : {}),
        ...(hasWeekly ? { weekly } : {}),
      };
    }
    if (Object.keys(defs).length > 0) out.defaults = defs;
  }

  return out;
}

interface TeamSpecFormProps {
  value: TeamSpec;
  onChange: (next: TeamSpec) => void;
  showDisplayName?: boolean;
  templateOptions?: string[];
  projectOptions?: string[];
}

export const TeamSpecForm: React.FC<TeamSpecFormProps> = ({
  value,
  onChange,
  showDisplayName = true,
  templateOptions = [],
}) => {
  const a2a = value.a2a || {};
  const defaults = value.defaults || {};

  return (
    <div className="space-y-6">
      {showDisplayName && (
        <div>
          <label htmlFor="team-displayName" className={labelClass}>
            Display Name
          </label>
          <input
            type="text"
            id="team-displayName"
            value={value.displayName || ''}
            onChange={(e) => onChange({ ...value, displayName: e.target.value })}
            placeholder="My Team"
            className={inputClass}
          />
        </div>
      )}

      <div>
        <label htmlFor="team-description" className={labelClass}>
          Description
        </label>
        <textarea
          id="team-description"
          value={value.description || ''}
          onChange={(e) => onChange({ ...value, description: e.target.value })}
          rows={3}
          placeholder="What does this team work on?"
          className={inputClass}
        />
      </div>

      <div>
        <Checkbox
          id="team-suspend"
          checked={Boolean(value.suspend)}
          onChange={(checked) => onChange({ ...value, suspend: checked })}
          label="Suspend all team members"
        />
      </div>

      {/* A2A */}
      <CollapsibleSection
        title="A2A Communication"
        defaultOpen={Boolean(
          a2a.enabled === false ||
            a2a.maxMessageBytes !== undefined ||
            a2a.rateLimit?.requestsPerMinute !== undefined ||
            a2a.rateLimit?.burst !== undefined
        )}
      >
        <div className="space-y-4">
          <Checkbox
            id="team-a2a-enabled"
            checked={a2a.enabled !== false}
            onChange={(checked) =>
              onChange({ ...value, a2a: { ...a2a, enabled: checked } })
            }
            label="Enable A2A communication within this team"
          />
          <div className="grid grid-cols-1 sm:grid-cols-3 gap-4">
            <div>
              <label htmlFor="team-a2a-maxbytes" className={labelClass}>
                Max Message Bytes
              </label>
              <input
                type="number"
                id="team-a2a-maxbytes"
                min={1}
                value={a2a.maxMessageBytes ?? ''}
                onChange={(e) =>
                  onChange({
                    ...value,
                    a2a: {
                      ...a2a,
                      maxMessageBytes: e.target.value === '' ? undefined : Number(e.target.value),
                    },
                  })
                }
                placeholder="65536"
                className={inputClass}
              />
            </div>
            <div>
              <label htmlFor="team-a2a-rpm" className={labelClass}>
                Requests / Minute
              </label>
              <input
                type="number"
                id="team-a2a-rpm"
                min={1}
                value={a2a.rateLimit?.requestsPerMinute ?? ''}
                onChange={(e) =>
                  onChange({
                    ...value,
                    a2a: {
                      ...a2a,
                      rateLimit: {
                        ...a2a.rateLimit,
                        requestsPerMinute:
                          e.target.value === '' ? undefined : Number(e.target.value),
                      },
                    },
                  })
                }
                placeholder="60"
                className={inputClass}
              />
            </div>
            <div>
              <label htmlFor="team-a2a-burst" className={labelClass}>
                Rate Limit Burst
              </label>
              <input
                type="number"
                id="team-a2a-burst"
                min={1}
                value={a2a.rateLimit?.burst ?? ''}
                onChange={(e) =>
                  onChange({
                    ...value,
                    a2a: {
                      ...a2a,
                      rateLimit: {
                        ...a2a.rateLimit,
                        burst: e.target.value === '' ? undefined : Number(e.target.value),
                      },
                    },
                  })
                }
                placeholder="10"
                className={inputClass}
              />
            </div>
          </div>
        </div>
      </CollapsibleSection>

      {/* Member Defaults */}
      <CollapsibleSection
        title="Member Defaults"
        defaultOpen={Boolean(
          defaults.templateRef?.name ||
            (defaults.projects && defaults.projects.length > 0) ||
            defaults.engine ||
            defaults.maxConcurrentJobs !== undefined ||
            defaults.sandbox?.roPaths?.length ||
            defaults.sandbox?.envAllow?.length
        )}
      >
        <div className="space-y-4">
          <div className="grid grid-cols-1 sm:grid-cols-3 gap-4">
            <div>
              <label htmlFor="team-default-template" className={labelClass}>
                Default Template
              </label>
              {templateOptions.length > 0 ? (
                <Select
                  id="team-default-template"
                  value={defaults.templateRef?.name || ''}
                  onChange={(v) =>
                    onChange({
                      ...value,
                      defaults: {
                        ...defaults,
                        templateRef: v ? { name: v } : undefined,
                      },
                    })
                  }
                  options={[
                    { value: '', label: 'None' },
                    ...templateOptions.map((t) => ({ value: t, label: t })),
                  ]}
                />
              ) : (
                <input
                  type="text"
                  id="team-default-template"
                  value={defaults.templateRef?.name || ''}
                  onChange={(e) =>
                    onChange({
                      ...value,
                      defaults: {
                        ...defaults,
                        templateRef: e.target.value ? { name: e.target.value } : undefined,
                      },
                    })
                  }
                  placeholder="devbox-template"
                  className={inputClass}
                />
              )}
            </div>
            <div>
              <label htmlFor="team-default-engine" className={labelClass}>
                Default Engine
              </label>
              <Select
                id="team-default-engine"
                value={defaults.engine || ''}
                onChange={(v) =>
                  onChange({
                    ...value,
                    defaults: { ...defaults, engine: v || undefined },
                  })
                }
                options={[
                  { value: '', label: 'Inherit' },
                  { value: 'opencode', label: 'OpenCode' },
                  { value: 'antigravity', label: 'Antigravity' },
                  { value: 'claude-code', label: 'Claude Code' },
                ]}
              />
            </div>
            <div>
              <label htmlFor="team-max-jobs" className={labelClass}>
                Max Concurrent Jobs
              </label>
              <input
                type="number"
                id="team-max-jobs"
                min={1}
                value={defaults.maxConcurrentJobs ?? ''}
                onChange={(e) =>
                  onChange({
                    ...value,
                    defaults: {
                      ...defaults,
                      maxConcurrentJobs: e.target.value === '' ? undefined : Number(e.target.value),
                    },
                  })
                }
                placeholder="4"
                className={inputClass}
              />
            </div>
          </div>

          <div>
            <label htmlFor="team-default-projects" className={labelClass}>
              Default Projects (comma-separated)
            </label>
            <input
              type="text"
              id="team-default-projects"
              value={(defaults.projects || []).join(', ')}
              onChange={(e) => {
                const parsed = e.target.value
                  .split(',')
                  .map((s) => s.trim())
                  .filter(Boolean);
                onChange({
                  ...value,
                  defaults: {
                    ...defaults,
                    projects: parsed.length > 0 ? parsed : undefined,
                  },
                });
              }}
              placeholder="default, web-app"
              className={inputClass}
            />
          </div>

          <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
            <div>
              <label htmlFor="team-sandbox-ro" className={labelClass}>
                Sandbox Read-Only Paths (comma-separated)
              </label>
              <input
                type="text"
                id="team-sandbox-ro"
                value={(defaults.sandbox?.roPaths || []).join(', ')}
                onChange={(e) => {
                  const parsed = e.target.value
                    .split(',')
                    .map((s) => s.trim())
                    .filter(Boolean);
                  onChange({
                    ...value,
                    defaults: {
                      ...defaults,
                      sandbox: { ...defaults.sandbox, roPaths: parsed },
                    },
                  });
                }}
                placeholder="/opt/tools, /etc/ssl"
                className={inputClass}
              />
            </div>
            <div>
              <label htmlFor="team-sandbox-env" className={labelClass}>
                Sandbox Env Allowlist (comma-separated)
              </label>
              <input
                type="text"
                id="team-sandbox-env"
                value={(defaults.sandbox?.envAllow || []).join(', ')}
                onChange={(e) => {
                  const parsed = e.target.value
                    .split(',')
                    .map((s) => s.trim())
                    .filter(Boolean);
                  onChange({
                    ...value,
                    defaults: {
                      ...defaults,
                      sandbox: { ...defaults.sandbox, envAllow: parsed },
                    },
                  });
                }}
                placeholder="GOPROXY, NPM_CONFIG_REGISTRY"
                className={inputClass}
              />
            </div>
          </div>
        </div>
      </CollapsibleSection>

      {/* Provider Quota */}
      <CollapsibleSection
        title="Provider Quota"
        defaultOpen={Boolean(defaults.quota?.fiveHour || defaults.quota?.weekly)}
      >
        <div className="space-y-4">
          <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
            <div>
              <label htmlFor="team-quota-5h-min" className={labelClass}>
                5-Hour Min Remaining (%)
              </label>
              <input
                type="number"
                id="team-quota-5h-min"
                min={0}
                max={100}
                value={defaults.quota?.fiveHour?.minRemainingPercent ?? ''}
                onChange={(e) =>
                  onChange({
                    ...value,
                    defaults: {
                      ...defaults,
                      quota: {
                        ...defaults.quota,
                        fiveHour: {
                          ...defaults.quota?.fiveHour,
                          minRemainingPercent:
                            e.target.value === '' ? undefined : Number(e.target.value),
                        },
                      },
                    },
                  })
                }
                placeholder="10"
                className={inputClass}
              />
            </div>
            <div>
              <label htmlFor="team-quota-5h-res" className={labelClass}>
                5-Hour Reserve (%)
              </label>
              <input
                type="number"
                id="team-quota-5h-res"
                min={0}
                max={100}
                value={defaults.quota?.fiveHour?.reservePercent ?? ''}
                onChange={(e) =>
                  onChange({
                    ...value,
                    defaults: {
                      ...defaults,
                      quota: {
                        ...defaults.quota,
                        fiveHour: {
                          ...defaults.quota?.fiveHour,
                          reservePercent:
                            e.target.value === '' ? undefined : Number(e.target.value),
                        },
                      },
                    },
                  })
                }
                placeholder="0"
                className={inputClass}
              />
            </div>
          </div>

          <div className="grid grid-cols-1 sm:grid-cols-3 gap-4 items-center">
            <div>
              <label htmlFor="team-quota-wk-min" className={labelClass}>
                Weekly Min Remaining (%)
              </label>
              <input
                type="number"
                id="team-quota-wk-min"
                min={0}
                max={100}
                value={defaults.quota?.weekly?.minRemainingPercent ?? ''}
                onChange={(e) =>
                  onChange({
                    ...value,
                    defaults: {
                      ...defaults,
                      quota: {
                        ...defaults.quota,
                        weekly: {
                          ...defaults.quota?.weekly,
                          minRemainingPercent:
                            e.target.value === '' ? undefined : Number(e.target.value),
                        },
                      },
                    },
                  })
                }
                placeholder="5"
                className={inputClass}
              />
            </div>
            <div>
              <label htmlFor="team-quota-wk-res" className={labelClass}>
                Weekly Reserve (%)
              </label>
              <input
                type="number"
                id="team-quota-wk-res"
                min={0}
                max={100}
                value={defaults.quota?.weekly?.reservePercent ?? ''}
                onChange={(e) =>
                  onChange({
                    ...value,
                    defaults: {
                      ...defaults,
                      quota: {
                        ...defaults.quota,
                        weekly: {
                          ...defaults.quota?.weekly,
                          reservePercent:
                            e.target.value === '' ? undefined : Number(e.target.value),
                        },
                      },
                    },
                  })
                }
                placeholder="0"
                className={inputClass}
              />
            </div>
            <div className="pt-4">
              <Checkbox
                id="team-quota-wk-pacing"
                checked={Boolean(defaults.quota?.weekly?.pacing)}
                onChange={(checked) =>
                  onChange({
                    ...value,
                    defaults: {
                      ...defaults,
                      quota: {
                        ...defaults.quota,
                        weekly: {
                          ...defaults.quota?.weekly,
                          pacing: checked,
                        },
                      },
                    },
                  })
                }
                label="Weekly pacing"
              />
            </div>
          </div>
        </div>
      </CollapsibleSection>
    </div>
  );
};

export default TeamSpecForm;
