import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import type { TestContext } from 'node:test';
import { loadConfig, loadSettings } from '../../lib/shared/config.js';
import { tempDirectory } from './temp-project.js';

function writeConfig(context: TestContext, config: unknown): string {
  const directory = tempDirectory(context, 'loadwise-config-options-');
  fs.writeFileSync(path.join(directory, 'loadwise.config.json'), JSON.stringify(config));
  return directory;
}

test('accepts valid per-rule options in rules and overrides and merges them in ruleOptions', (context) => {
  const directory = writeConfig(context, {
    rules: {
      'deep-control-flow': { level: 'warn', options: { maxDepth: 3 } },
      'high-branch-complexity': { level: 'error', options: { maxComplexity: 12 } },
      'long-parameter-list': { level: 'warn', options: { maxParams: 4 } },
      'large-module': { level: 'warn', options: { maxLines: 500 } },
      'bcrypt-low-cost': { level: 'error', options: { minCost: 12 } },
    },
    overrides: [
      {
        files: ['src/legacy/**'],
        rules: {
          'deep-control-flow': { level: 'warn', options: { maxDepth: 6 } },
        },
      },
    ],
  });

  const loaded = loadConfig({ directory });
  assert.ok(loaded);
  const settings = loadSettings({ directory });
  assert.deepEqual(settings.ruleOptions('deep-control-flow', 'src/app.ts'), { maxDepth: 3 });
  assert.deepEqual(settings.ruleOptions('deep-control-flow', 'src/legacy/old.ts'), { maxDepth: 6 });
  assert.deepEqual(settings.ruleOptions('bcrypt-low-cost'), { minCost: 12 });
  assert.equal(settings.ruleOptions('floating-promise'), undefined);
});

test('only matching rule settings need a file path to resolve overrides', (context) => {
  const directory = writeConfig(context, {
    rules: { 'large-class': { level: 'off', options: { maxMethods: 4 } } },
    overrides: [
      { files: ['src/**'], rules: { 'floating-promise': 'off' } },
      { files: ['src/**'], rules: { 'large-class': { level: 'error', options: { maxLines: 60 } } } },
      { files: ['src/worker.ts'], rules: { 'large-class': 'warn' } },
    ],
  });
  const settings = loadSettings({ directory });
  const relative = context.mock.method(path, 'relative');
  const file = 'src/worker.ts';
  const enabled = settings.isRuleEnabled('large-module', directory, file);
  const optionless = settings.ruleOptions('floating-promise', file);
  const skippedPaths = relative.mock.callCount();
  const reenabled = settings.isRuleEnabled('large-class', directory, file);
  const options = settings.ruleOptions('large-class', file);
  relative.mock.restore();
  assert.equal(skippedPaths, 0);
  assert.equal(enabled, true);
  assert.equal(optionless, undefined);
  assert.equal(reenabled, true);
  assert.deepEqual(options, { maxMethods: 4, maxLines: 60 });
});

test('file overrides and ignores do not silence findings on the project itself', (context) => {
  const directory = writeConfig(context, {
    rules: { 'large-module': 'warn', 'large-class': 'off' },
    overrides: [{ files: ['**'], rules: { 'large-module': 'off' } }],
    ignore: ['packages/**'],
  });
  const settings = loadSettings({ directory });
  const project = { ruleId: 'large-module', message: 'project' };
  const findings = [project, { ...project, file: 'src/a.ts' }, { ...project, ruleId: 'large-class' }];
  assert.deepEqual(settings.apply(findings, path.join(directory, 'packages/app')), [{ ...project, level: 'warn' }]);
});

test('a child base level supersedes a parent override but its own override can re-enable the rule', (context) => {
  const rule = 'large-module';
  const parent = writeConfig(context, {
    ignore: ['app/private/**'],
    overrides: [{ files: ['app/src/**'], rules: { [rule]: 'warn' } }],
  });
  const directory = path.join(parent, 'app');
  fs.mkdirSync(directory);
  const child = {
    extends: '../loadwise.config.json',
    ignore: [{ include: 'private/example.ts' }],
    rules: { [rule]: 'off' },
  };
  const filename = path.join(directory, 'loadwise.config.json');
  fs.writeFileSync(filename, JSON.stringify(child));
  const settings = loadSettings({ directory });
  assert.equal(settings.isRuleOffEverywhere(rule), true);
  assert.equal(settings.isRuleEnabled(rule, directory, 'src/a.ts'), false);
  assert.equal(settings.isIgnored?.(directory, 'private/example.ts'), true);
  const overrides = [{ files: ['src/**'], rules: { [rule]: 'error' } }];
  fs.writeFileSync(filename, JSON.stringify({ ...child, overrides }));
  assert.equal(loadSettings({ directory }).isRuleOffEverywhere(rule), false);
});

test('rejects unknown option names on configurable and non-configurable rules', (context) => {
  const unknownForConfigurable = writeConfig(context, {
    rules: {
      'deep-control-flow': { level: 'warn', options: { maxComplexity: 5 } },
    },
  });
  assert.throws(
    () => loadConfig({ directory: unknownForConfigurable }),
    /unknown option "maxComplexity" for rule "deep-control-flow" in rules/,
  );

  const unknownForPlainRule = writeConfig(context, {
    rules: {
      'floating-promise': { level: 'warn', options: { maxDepth: 2 } },
    },
  });
  assert.throws(
    () => loadConfig({ directory: unknownForPlainRule }),
    /unknown option "maxDepth" for rule "floating-promise" in rules/,
  );

  const emptyForPlainRule = writeConfig(context, {
    overrides: [
      {
        files: ['src/**'],
        rules: {
          'floating-promise': { level: 'warn', options: {} },
        },
      },
    ],
  });
  assert.throws(
    () => loadConfig({ directory: emptyForPlainRule }),
    /rule "floating-promise" in overrides\[0\]\.rules does not accept options/,
  );
});

test('GraphQL depth and batching rules validate levels and reject unused numeric options', (context) => {
  const configured = writeConfig(context, {
    rules: {
      'graphql-query-depth-unbounded': { level: 'warn' },
      'graphql-batching-unbounded': 'error',
    },
  });
  assert.ok(loadConfig({ directory: configured }));

  const unsupported = writeConfig(context, {
    rules: {
      'graphql-query-depth-unbounded': { level: 'warn', options: { maxDepth: 8 } },
    },
    overrides: [
      {
        files: ['src/legacy/**'],
        rules: {
          'graphql-batching-unbounded': { level: 'error', options: { maxBatchSize: 10 } },
        },
      },
    ],
  });
  assert.throws(
    () => loadConfig({ directory: unsupported }),
    /graphql-query-depth-unbounded[\s\S]*graphql-batching-unbounded/,
  );
});

test('rejects invalid option value types, non-object options, and out-of-range values', (context) => {
  const wrongType = writeConfig(context, {
    rules: {
      'long-parameter-list': { level: 'warn', options: { maxParams: '5' } },
      'large-module': { level: 'warn', options: { maxLines: 10.5 } },
    },
  });
  assert.throws(
    () => loadConfig({ directory: wrongType }),
    /option "maxParams" for rule "long-parameter-list" in rules must be a integer[\s\S]*option "maxLines" for rule "large-module" in rules must be a integer/,
  );

  const belowMin = writeConfig(context, {
    rules: {
      'bcrypt-low-cost': { level: 'error', options: { minCost: 0 } },
    },
  });
  assert.throws(
    () => loadConfig({ directory: belowMin }),
    /option "minCost" for rule "bcrypt-low-cost" in rules must be >= 1/,
  );

  const nonObjectOptions = writeConfig(context, {
    rules: {
      'deep-control-flow': { level: 'warn', options: [3] },
    },
  });
  assert.throws(
    () => loadConfig({ directory: nonObjectOptions }),
    /rules\.deep-control-flow\.options must be an object/,
  );
});
