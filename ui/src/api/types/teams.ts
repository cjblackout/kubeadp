import type { AgentHost, Condition } from './common';
// Team types (computed from agents, sessions and jobs).

export interface TeamJob {
  name: string;
  displayName?: string;
  state: string;
}

export interface TeamSession {
  name: string;
  displayName?: string;
  phase: string;
  engine?: string;
  restarts?: number;
  jobs?: TeamJob[];
}

export interface TeamMember {
  name: string;
  hosts: AgentHost[];
  engine?: 'opencode' | 'antigravity' | 'claude-code';
  engineSource?: 'spec' | 'default';
  ready: boolean;
  suspended: boolean;
  activeJobs: number;
  sessions?: TeamSession[];
}

export interface TeamJobCounts {
  running: number;
  queued: number;
}

export interface TeamA2ASpec {
  enabled?: boolean;
}

export interface TeamSpec {
  displayName?: string;
  description?: string;
  a2a?: TeamA2ASpec;
}

export interface CreateTeamRequest extends TeamSpec {
  name: string;
}

export interface Team {
  group: string;
  namespace?: string;
  valid: boolean;
  status?: 'Healthy' | 'Incomplete' | 'Unavailable';
  reason?: string;
  members: TeamMember[];
  jobs: TeamJobCounts;
  conditions?: Condition[];
  displayName?: string;
  description?: string;
  spec?: TeamSpec;
  createdAt?: string;
}

export interface TeamListResponse {
  teams: Team[];
  total: number;
}
