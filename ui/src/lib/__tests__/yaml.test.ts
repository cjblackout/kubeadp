import { describe, it, expect } from 'vitest';
import { resourceToYaml } from '../yaml';

describe('resourceToYaml', () => {
  it('orders standard Kubernetes fields and strips metadata.managedFields', () => {
    const yaml = resourceToYaml({
      status: { ready: true },
      spec: { displayName: 'Demo' },
      metadata: {
        name: 'demo',
        namespace: 'default',
        managedFields: [{ manager: 'kubectl' }],
      },
      kind: 'Project',
      apiVersion: 'kubeadp.io/v1alpha1',
    });

    const lines = yaml.trim().split('\n');
    expect(lines[0]).toBe('apiVersion: kubeadp.io/v1alpha1');
    expect(lines[1]).toBe('kind: Project');
    expect(yaml).toContain('name: demo');
    expect(yaml).toContain('namespace: default');
    expect(yaml).not.toContain('managedFields');
    expect(yaml.indexOf('metadata:')).toBeLessThan(yaml.indexOf('spec:'));
    expect(yaml.indexOf('spec:')).toBeLessThan(yaml.indexOf('status:'));
  });

  it('applies apiVersion and kind defaults when omitted on the resource', () => {
    const yaml = resourceToYaml(
      {
        metadata: { name: 'team-a', namespace: 'default' },
        spec: { suspend: false },
      },
      { apiVersion: 'kubeadp.io/v1alpha1', kind: 'Team' }
    );

    expect(yaml).toContain('apiVersion: kubeadp.io/v1alpha1');
    expect(yaml).toContain('kind: Team');
    expect(yaml).toContain('suspend: false');
  });
});
