import type { AgentQuotaSummary } from '../api/client';

export type QuotaCreateOutcome = 'denied' | 'held' | 'recorded' | null;

export function quotaCreateOutcome(quotaStatus?: AgentQuotaSummary): QuotaCreateOutcome {
  if (!quotaStatus) return null;
  const { enforcement, canUsePercent, violation } = quotaStatus;
  if (enforcement === 'Strict' && canUsePercent === 0) return 'denied';
  if (enforcement === 'Warn' && (violation === true || canUsePercent === 0)) return 'held';
  if (enforcement === 'Audit') return 'recorded';
  return null;
}

const OUTCOME_COPY: Record<Exclude<QuotaCreateOutcome, null>, { message: string; className: string; icon: string }> = {
  denied: {
    message:
      'This Agent has strict provider quota enforcement with 0% available. A job submitted now will be denied and will not start.',
    className: 'bg-red-50 border-red-200 text-red-800',
    icon: 'M12 9v2m0 4h.01M10.29 3.86l-8.02 13.89A1.5 1.5 0 0 0 3.55 20h16.9a1.5 1.5 0 0 0 1.28-2.25L13.71 3.86a1.5 1.5 0 0 0-2.42 0z',
  },
  held: {
    message:
      'This Agent has warn provider quota enforcement and a current violation. A job submitted now will be held and will not start until it is overridden or re-applied.',
    className: 'bg-amber-50 border-amber-200 text-amber-800',
    icon: 'M12 8v4m0 4h.01M12 21a9 9 0 1 0 0-18 9 9 0 0 0 0 18z',
  },
  recorded: {
    message:
      'This Agent has audit provider quota enforcement. A job submitted now will start; any quota impact is recorded but not enforced.',
    className: 'bg-sky-50 border-sky-200 text-sky-800',
    icon: 'M11 5H6a2 2 0 0 0-2 2v11a2 2 0 0 0 2 2h11a2 2 0 0 0 2-2v-5m-1.41 1.41A3 3 0 1 1 20.59 13 3 3 0 0 1 17.59 14.41z',
  },
};

export function QuotaCreateWarning({
  quotaStatus,
  agentLabel,
}: {
  quotaStatus?: AgentQuotaSummary;
  agentLabel: string;
}) {
  const outcome = quotaCreateOutcome(quotaStatus);
  if (!outcome) return null;
  const copy = OUTCOME_COPY[outcome];
  return (
    <div
      role="status"
      className={`flex items-start gap-2.5 rounded-lg border px-3 py-2.5 ${copy.className}`}
    >
      <svg className="w-4 h-4 mt-0.5 shrink-0" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2">
        <path d={copy.icon} strokeLinecap="round" strokeLinejoin="round" />
      </svg>
      <p className="text-xs leading-relaxed">
        <span className="font-semibold">{agentLabel}:</span> {copy.message}
      </p>
    </div>
  );
}

export default QuotaCreateWarning;
