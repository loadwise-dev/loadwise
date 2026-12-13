import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import test, { mock } from 'node:test';
import type { TestContext } from 'node:test';
import { collectFixSignals } from '../../lib/shared/reporting/automatic-fix-signal.js';
import { loadConfig, loadSettings } from '../../lib/shared/config.js';
import { discoverWorkspaces, selectWorkspaces } from '../../lib/shared/workspaces.js';
import { tempDirectory } from './temp-project.js';

function projectWith(context: TestContext, files: Record<string, string | object>): string {
  const directory = fs.realpathSync.native(tempDirectory(context, 'loadwise-config-messages-'));
  for (const [name, contents] of Object.entries(files)) {
    fs.mkdirSync(path.dirname(path.join(directory, name)), { recursive: true });
    fs.writeFileSync(path.join(directory, name), typeof contents === 'string' ? contents : JSON.stringify(contents));
  }
  return directory;
}

test('unknown rule ids, config keys and rule options suggest the nearest name', (context) => {
  const ruleId = projectWith(context, { 'loadwise.config.json': { rules: { 'large-modul': 'warn' } } });
  assert.throws(
    () => loadConfig({ directory: ruleId }),
    /unknown rule id "large-modul" in rules\. Did you mean "large-module"\?/,
  );

  const topLevel = projectWith(context, { 'loadwise.config.json': { rulez: {} } });
  assert.throws(
    () => loadConfig({ directory: topLevel }),
    /unknown key "rulez"\. Allowed keys: .*Did you mean "rules"\?/,
  );

  const ruleOption = projectWith(context, {
    'loadwise.config.json': { rules: { 'deep-control-flow': { level: 'warn', options: { maxDepht: 3 } } } },
  });
  assert.throws(() => loadConfig({ directory: ruleOption }), /unknown option "maxDepht".*Did you mean "maxDepth"\?/);

  const settingKey = projectWith(context, { 'loadwise.config.json': { rules: { 'large-module': { levl: 'warn' } } } });
  assert.throws(() => loadConfig({ directory: settingKey }), /unknown option "levl".*Did you mean "level"\?/);

  const unrelated = projectWith(context, { 'loadwise.config.json': { rules: { zzzzzzzzzzzz: 'warn' } } });
  assert.throws(
    () => loadConfig({ directory: unrelated }),
    (error: Error) => error.message.endsWith('unknown rule id "zzzzzzzzzzzz" in rules.'),
  );
});

test('--ignore with a mistyped rule id suggests the nearest one', (context) => {
  const directory = projectWith(context, {});
  assert.throws(
    () => loadSettings({ directory, ignore: ['large-modul'] }),
    /Unknown rule id: large-modul Did you mean "large-module"\?/,
  );
});

test('a syntax error in loadwise.config.json reports its line and column', (context) => {
  const directory = projectWith(context, {
    'loadwise.config.json': '{\n  "rules": {\n    "large-module": warn\n  }\n}',
  });
  assert.throws(() => loadConfig({ directory }), /Invalid JSON in .*loadwise\.config\.json:3:\d+/);
});

test('a lone loadwise.config.jsonc loads, and one beside loadwise.config.json is noted once in the parent run', (context) => {
  const jsoncOnly = projectWith(context, {
    'loadwise.config.jsonc': '{ "rules": { "large-module": "off" } } // policy',
  });
  const errors = mock.method(console, 'error', () => {});
  context.after(() => errors.mock.restore());

  const loaded = loadSettings({ directory: jsoncOnly });
  assert.equal(loaded.filename, path.join(jsoncOnly, 'loadwise.config.jsonc'));
  assert.equal(loaded.isRuleOffEverywhere('large-module'), true);
  assert.equal(errors.mock.callCount(), 0);

  const withJson = projectWith(context, { 'loadwise.config.json': {}, 'loadwise.config.jsonc': '{}' });
  assert.equal(loadSettings({ directory: withJson }).filename, path.join(withJson, 'loadwise.config.json'));
  loadSettings({ directory: withJson });
  assert.equal(errors.mock.callCount(), 1);
  assert.match(
    String(errors.mock.calls[0].arguments[0]),
    /loadwise\.config\.jsonc is ignored because loadwise\.config\.json .*--loadwise-config loadwise\.config\.jsonc/,
  );
  const checkRun = projectWith(context, { 'loadwise.config.json': {}, 'loadwise.config.jsonc': '{}' });
  loadSettings({ directory: checkRun, configFlag: '--config' });
  assert.match(
    String(errors.mock.calls[1].arguments[0]),
    /select loadwise\.config\.jsonc with --config loadwise\.config\.jsonc/,
  );

  const childRun = projectWith(context, { 'loadwise.config.json': {}, 'loadwise.config.jsonc': '{}' });
  process.env[collectFixSignals] = '0';
  context.after(() => delete process.env[collectFixSignals]);
  loadSettings({ directory: childRun });
  assert.equal(errors.mock.callCount(), 2);

  const explicit = projectWith(context, { 'loadwise.config.json': {}, 'loadwise.config.jsonc': '{}' });
  delete process.env[collectFixSignals];
  loadSettings({ directory: explicit, explicit: path.join(explicit, 'loadwise.config.jsonc') });
  assert.equal(errors.mock.callCount(), 2);
});

const monorepoFiles = {
  'package.json': { workspaces: ['packages/*'] },
  'packages/web/package.json': { name: '@org/web' },
  'packages/web/tsconfig.json': {},
  'packages/api/package.json': { name: '@org/api' },
  'packages/api/tsconfig.json': {},
  'packages/other-web/package.json': { name: '@other/web' },
  'packages/other-web/tsconfig.json': {},
};

test('--workspace accepts an unscoped name when exactly one package matches', (context) => {
  const root = projectWith(context, monorepoFiles);
  assert.deepEqual(
    discoverWorkspaces(root, ['api'], root).packages.map(({ name }) => name),
    ['@org/api'],
  );
  const packages = discoverWorkspaces(root).packages;
  assert.deepEqual(
    selectWorkspaces(packages, root, ['api'], root).map(({ name }) => name),
    ['@org/api'],
  );
  assert.throws(() => discoverWorkspaces(root, ['web'], root), /matches no workspace package/);
});

test('--workspace with no match lists the available names and suggests the nearest', (context) => {
  const root = projectWith(context, monorepoFiles);
  assert.throws(
    () => discoverWorkspaces(root, ['@org/ap'], root),
    /--workspace @org\/ap matches no workspace package\. Available: @org\/api, @org\/web, @other\/web\. Did you mean "@org\/api"\?/,
  );
  assert.throws(
    () => selectWorkspaces(discoverWorkspaces(root).packages, root, ['@org/ap'], root),
    /Available: @org\/api, @org\/web, @other\/web\. Did you mean "@org\/api"\?/,
  );
});

test('--workspace caps the listed names and counts the rest', (context) => {
  const files: Record<string, string | object> = { 'package.json': { workspaces: ['packages/*'] } };
  for (let index = 0; index < 13; index++) {
    files[`packages/p${index}/package.json`] = { name: `pkg-${String(index).padStart(2, '0')}` };
    files[`packages/p${index}/tsconfig.json`] = {};
  }
  const root = projectWith(context, files);
  assert.throws(() => discoverWorkspaces(root, ['nothing-like-it'], root), /Available: pkg-00, .*pkg-09 and 3 more\.$/);
});
