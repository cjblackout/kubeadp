import { describe, expect, it } from 'vitest';
import {
  resolveSchemaPath,
  validateYamlAgainstSchema,
  type OpenAPISchemaNode,
} from '../schemaValidator';

const sampleSchema: OpenAPISchemaNode = {
  type: 'object',
  properties: {
    podSpec: {
      type: 'object',
      properties: {
        lifecycle: {
          type: 'object',
          properties: {
            postStart: {
              type: 'object',
              properties: {
                exec: {
                  type: 'object',
                  properties: {
                    command: {
                      type: 'array',
                      items: { type: 'string' },
                    },
                  },
                },
                sleep: {
                  type: 'object',
                  properties: {
                    seconds: { type: 'integer', minimum: 1 },
                  },
                },
                httpGet: {
                  type: 'object',
                  required: ['port'],
                  properties: {
                    path: { type: 'string' },
                    port: { 'x-kubernetes-int-or-string': true },
                  },
                },
              },
            },
          },
        },
        extraVolumes: {
          type: 'array',
          items: {
            type: 'object',
            required: ['name'],
            properties: {
              name: { type: 'string' },
              emptyDir: {
                type: 'object',
                properties: {
                  medium: { type: 'string', enum: ['', 'Memory'] },
                },
              },
            },
          },
        },
      },
    },
  },
};

describe('schemaValidator', () => {
  it('resolves nested properties and array items', () => {
    const postStart = resolveSchemaPath(sampleSchema, ['podSpec', 'lifecycle', 'postStart']);
    expect(postStart?.properties?.exec).toBeDefined();

    const volumeItem = resolveSchemaPath(sampleSchema, ['podSpec', 'extraVolumes', '[]']);
    expect(volumeItem?.required).toEqual(['name']);
  });

  it('treats empty input as valid undefined', () => {
    const res = validateYamlAgainstSchema('   \n  ', sampleSchema);
    expect(res.valid).toBe(true);
    expect(res.value).toBeUndefined();
    expect(res.errors).toEqual([]);
  });

  it('reports line numbers for unknown fields and type errors', () => {
    const postStart = resolveSchemaPath(sampleSchema, ['podSpec', 'lifecycle', 'postStart']);
    const yaml = `exec:\n  command:\n    - /bin/sh\n  bogus: true\nsleep:\n  seconds: 0\n`;
    const res = validateYamlAgainstSchema(yaml, postStart);
    expect(res.valid).toBe(false);
    expect(res.errors).toEqual(
      expect.arrayContaining([
        expect.objectContaining({ line: 4, path: 'exec.bogus' }),
        expect.objectContaining({ line: 6, path: 'sleep.seconds' }),
      ]),
    );
  });

  it('accepts int-or-string and enforces required fields', () => {
    const postStart = resolveSchemaPath(sampleSchema, ['podSpec', 'lifecycle', 'postStart']);
    expect(
      validateYamlAgainstSchema('httpGet:\n  path: /ready\n  port: 8080\n', postStart).valid,
    ).toBe(true);
    expect(
      validateYamlAgainstSchema('httpGet:\n  path: /ready\n  port: http\n', postStart).valid,
    ).toBe(true);

    const missingPort = validateYamlAgainstSchema('httpGet:\n  path: /ready\n', postStart);
    expect(missingPort.valid).toBe(false);
    expect(missingPort.errors[0]).toMatchObject({ path: 'httpGet.port' });
  });

  it('enforces enum values and reports YAML syntax errors with line numbers', () => {
    const volSchema = resolveSchemaPath(sampleSchema, ['podSpec', 'extraVolumes', '[]']);
    const badEnum = validateYamlAgainstSchema('name: tmp\nemptyDir:\n  medium: SSD\n', volSchema);
    expect(badEnum.valid).toBe(false);
    expect(badEnum.errors[0]).toMatchObject({ line: 3, path: 'emptyDir.medium' });

    const badYaml = validateYamlAgainstSchema('name: tmp\n  bad: [unterminated\n', volSchema);
    expect(badYaml.valid).toBe(false);
    expect(badYaml.errors[0].line).toBeGreaterThanOrEqual(1);
  });
});
