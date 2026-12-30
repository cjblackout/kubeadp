import type { Team } from '../api/client';

export type TeamHealthStatus = 'Healthy' | 'Incomplete' | 'Unavailable';

export interface TeamHealthView {
  status: TeamHealthStatus;
  reason: string;
  notReadyMembers: string[];
  tone: 'ok' | 'warn' | 'error';
  textClass: string;
  dotClass: string;
}

export function teamHealth(team: Pick<Team, 'valid' | 'status' | 'reason' | 'members' | 'conditions'>): TeamHealthView {
  const members = team.members || [];
  // A suspended member is not "not ready": it is paused on purpose and does
  // not make the team unavailable (decided behaviour).
  const notReadyMembers = members.filter((m) => !m.ready && !m.suspended).map((m) => m.name);
  const hasInvalidCondition = (team.conditions || []).some(
    (c) => (c.type === 'Valid' || c.type === 'TeamValid') && c.status === 'False'
  );
  const status: TeamHealthStatus =
    members.length === 0
      ? 'Incomplete'
      : team.status ??
        (notReadyMembers.length > 0
          ? 'Unavailable'
          : !hasInvalidCondition && team.valid
          ? 'Healthy'
          : 'Incomplete');

  const reason =
    team.reason ||
    (team.conditions?.map((c) => c.message || c.reason).filter(Boolean).join('; ')) ||
    (members.length === 0
      ? 'No agents reference this team'
      : status === 'Healthy'
      ? 'All team members are ready'
      : status === 'Unavailable'
      ? 'One or more team members are not ready'
      : 'The team is incomplete');

  if (status === 'Healthy') {
    return {
      status,
      reason,
      notReadyMembers,
      tone: 'ok',
      textClass: 'text-emerald-600',
      dotClass: 'bg-emerald-500',
    };
  }
  if (status === 'Unavailable') {
    return {
      status,
      reason,
      notReadyMembers,
      tone: 'error',
      textClass: 'text-red-600',
      dotClass: 'bg-red-500',
    };
  }
  return {
    status,
    reason,
    notReadyMembers,
    tone: 'warn',
    textClass: 'text-amber-600',
    dotClass: 'bg-amber-500',
  };
}
