import type { Team } from '../api/client';

export type TeamHealthStatus = 'Healthy' | 'Incomplete' | 'Unavailable';

export interface TeamHealthView {
  status: TeamHealthStatus;
  reason: string;
  notReadyMembers: string[];
  badgeClass: string;
  textClass: string;
  dotClass: string;
}

export function teamHealth(team: Pick<Team, 'valid' | 'status' | 'reason' | 'members' | 'conditions'>): TeamHealthView {
  const notReadyMembers = (team.members || []).filter((m) => !m.ready).map((m) => m.name);
  const status: TeamHealthStatus =
    team.status ??
    (notReadyMembers.length > 0 ? 'Unavailable' : team.valid ? 'Healthy' : 'Incomplete');

  const reason =
    team.reason ||
    (team.conditions?.map((c) => c.message || c.reason).filter(Boolean).join('; ')) ||
    (status === 'Healthy' ? 'All team members are ready' : status === 'Unavailable' ? 'One or more team members are not ready' : 'Team is incomplete');

  if (status === 'Healthy') {
    return {
      status,
      reason,
      notReadyMembers,
      badgeClass: 'bg-emerald-100 text-emerald-700',
      textClass: 'text-emerald-600',
      dotClass: 'bg-emerald-500',
    };
  }
  if (status === 'Unavailable') {
    return {
      status,
      reason,
      notReadyMembers,
      badgeClass: 'bg-red-100 text-red-700',
      textClass: 'text-red-600',
      dotClass: 'bg-red-500',
    };
  }
  return {
    status,
    reason,
    notReadyMembers,
    badgeClass: 'bg-amber-100 text-amber-700',
    textClass: 'text-amber-600',
    dotClass: 'bg-amber-500',
  };
}
