import assert from 'node:assert/strict';
import { test } from 'node:test';
import { lint } from '../helpers.js';
import { reasonOf } from '../../types/finding-reason.js';

const projection = `
  const compact = (fields: Record<string, unknown>) =>
    Object.keys(fields).filter(key => fields[key] !== undefined)
      .reduce((out, key) => ({ ...out, [key]: fields[key] }), {});
`;

function reports(source: string) {
  return lint(source).filter((finding) => finding.ruleId === 'reduce-copy-accumulator');
}

test('a local projection is contextual when every caller supplies only fixed fields', () => {
  const results = reports(`${projection}
    export function prepare(enabled: boolean) {
      const options: Record<string, any> = { enabled };
      options.meta = compact({ enabled, ...(enabled && { verbose: true }) });
      if (enabled) options.format = { type: 'text' };
      if (options.format) options.format = compact(options.format);
      return compact(options);
    }
  `);
  assert.equal(results.length, 1);
  assert.match(reasonOf(results[0]), /fixed fields/);
});

test('arbitrary records, computed assignments and aliases keep projection copies actionable', () => {
  const cases = [
    'compact({ ...record });',
    'options[key] = true; compact(options);',
    'Object.assign(options, record); compact(options);',
    'options.format = record; compact(options.format);',
    'compact({ enabled: true }); compact(record);',
    'compact({ enabled: true }); const alias = compact; alias(record);',
  ];
  for (const usage of cases) {
    const results = reports(`${projection}
      export const run = (record: Record<string, unknown>, key: string) => {
        const options: Record<string, any> = {};
        ${usage}
      };
    `);
    assert.equal(results.length, 1, usage);
    assert.equal(results[0]?.contextualReason, undefined, usage);
  }
});

test('named and renamed exports can have other callers outside this module', () => {
  for (const statement of ['export { compact };', 'export { compact as project };']) {
    const results = reports(`${projection} compact({ enabled: true }); ${statement}`);
    assert.equal(results.length, 1, statement);
    assert.equal(results[0]?.contextualReason, undefined, statement);
  }
});
