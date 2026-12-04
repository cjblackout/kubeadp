import { describe, it, expect } from 'vitest';
import {
  jobStatusStyles,
  getJobStatusStyle,
  runningStatCardClasses,
  runningNumberClass,
  runningPillClasses,
  successRateColors,
  sessionPhaseBadgeClasses,
} from '../jobStatus';

describe('jobStatus', () => {
  describe('jobStatusStyles', () => {
    it('styles running with blue', () => {
      expect(jobStatusStyles.running).toEqual({
        bg: 'bg-blue-50',
        text: 'text-blue-700',
        dot: 'bg-blue-400',
        border: 'border-blue-200',
      });
    });

    it('keeps the other phases on their existing colors', () => {
      expect(jobStatusStyles.pending.text).toBe('text-slate-600');
      expect(jobStatusStyles.queued.text).toBe('text-amber-700');
      expect(jobStatusStyles.completed.text).toBe('text-emerald-700');
      expect(jobStatusStyles.failed.text).toBe('text-red-700');
    });
  });

  describe('getJobStatusStyle', () => {
    it.each([
      ['Running', 'running'],
      ['RUNNING', 'running'],
      ['Pending', 'pending'],
      ['queued', 'queued'],
      ['Completed', 'completed'],
      ['Failed', 'failed'],
    ])('resolves %s case-insensitively', (phase, key) => {
      expect(getJobStatusStyle(phase)).toBe(jobStatusStyles[key]);
    });

    it('falls back to pending for unknown phases', () => {
      expect(getJobStatusStyle('SomethingElse')).toBe(jobStatusStyles.pending);
    });
  });

  it('runningStatCardClasses is blue', () => {
    expect(runningStatCardClasses).toEqual({
      color: 'bg-blue-50/80 border-blue-200 text-blue-700',
      accent: 'text-blue-900',
    });
  });

  it('runningNumberClass is blue', () => {
    expect(runningNumberClass).toBe('text-blue-600');
  });

  it('runningPillClasses is blue', () => {
    expect(runningPillClasses).toEqual({
      surface: 'bg-blue-50 border-blue-100',
      ping: 'bg-blue-400',
      dot: 'bg-blue-500',
      text: 'text-blue-700',
    });
  });

  it('successRateColors uses green/blue/red', () => {
    expect(successRateColors).toEqual({
      completed: 'bg-emerald-400',
      running: 'bg-blue-400',
      failed: 'bg-red-400',
    });
  });

  describe('sessionPhaseBadgeClasses', () => {
    it.each([
      ['Running', 'bg-blue-100 text-blue-700'],
      ['Pending', 'bg-blue-100 text-blue-700'],
    ])('maps %s to blue', (phase, expected) => {
      expect(sessionPhaseBadgeClasses(phase)).toBe(expected);
    });

    it('maps Stopped to stone', () => {
      expect(sessionPhaseBadgeClasses('Stopped')).toBe('bg-stone-100 text-stone-600');
    });

    it('maps Failed to rose', () => {
      expect(sessionPhaseBadgeClasses('Failed')).toBe('bg-rose-100 text-rose-700');
    });
  });
});
