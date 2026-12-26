import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import type { TestContext } from 'node:test';
import { buildTriage, formatTriage } from '../../../lib/shared/agent/agent-triage.js';
import { runAgentVerdicts } from '../../../lib/shared/agent/agent-verdicts.js';
import { enableHistory, saveReviewOutcomes } from '../../../lib/shared/fix/fix-history.js';
import { helperCalls, savedFalsePositives, suggestModels } from '../../../lib/shared/agent/model-suggestions.js';
import { isolateHistory } from '../history-test-state.js';
import { tempProject } from '../temp-project.js';
isolateHistory();

const helper = 'export function toTenantPath(target: string) { return target.trim(); }\n';
const routes = (names: string) =>
  [
    "import { toTenantPath } from './lib/urls';",
    "import { other } from 'some-package';",
    'declare const app: any;',
    ...names
      .split(',')
      .map(
        (name, index) => `app.get('/${name}${index}', (req: any, res: any) => res.redirect(${name}(req.query.next)));`,
      ),
  ].join('\n');

function projectWith(context: TestContext, files: Record<string, string>): string {
  const directory = tempProject(context, files);
  fs.mkdirSync(path.join(directory, '.git'));
  enableHistory(directory);
  return directory;
}

function falsePositive(line: number, ruleId = 'open-redirect') {
  return {
    id: `${ruleId}${line}`,
    checker: 'sec',
    ruleId,
    file: 'src/routes.ts',
    line,
    status: 'false-positive',
    evidence: 'safe',
  };
}

const threeRoutes = routes('toTenantPath,toTenantPath,toTenantPath');

test('three false-positive verdicts through one project helper produce a ready-to-paste suggestion', (context) => {
  const directory = projectWith(context, { 'src/routes.ts': threeRoutes, 'src/lib/urls.ts': helper });
  saveReviewOutcomes(directory, [falsePositive(4), falsePositive(5), falsePositive(6)]);
  const suggestions = suggestModels(savedFalsePositives(directory), directory);
  assert.deepEqual(suggestions, [
    {
      group: 'sanitizers',
      entry: { module: './src/lib/urls', export: 'toTenantPath', kinds: ['redirect'] },
      verdicts: 3,
      ruleIds: ['open-redirect'],
    },
  ]);
  const triage = buildTriage({}, { checkers: ['perf'], includeReviewFirst: false, fileBase: directory });
  assert.deepEqual(triage.modelSuggestions, suggestions);
  const text = formatTriage(triage);
  assert.match(text, /a suggestion to review; Loadwise never applies it/);
  assert.match(text, /"module": "\.\/src\/lib\/urls"/);
  assert.equal(fs.existsSync(path.join(directory, 'loadwise.config.json')), false);
});

test('two verdicts, other-rule verdicts and package helpers suggest nothing', (context) => {
  const directory = projectWith(context, {
    'src/routes.ts': threeRoutes.replaceAll('toTenantPath(', 'other('),
    'src/lib/urls.ts': helper,
  });
  saveReviewOutcomes(directory, [falsePositive(4), falsePositive(5), falsePositive(6)]);
  assert.deepEqual(suggestModels(savedFalsePositives(directory), directory), []);
  const site = { file: path.join(directory, 'src/routes.ts'), line: 4 };
  assert.deepEqual(helperCalls([site], directory)(site), []);

  const few = projectWith(context, { 'src/routes.ts': threeRoutes, 'src/lib/urls.ts': helper });
  saveReviewOutcomes(few, [falsePositive(4), falsePositive(5), falsePositive(6, 'weak-hash')]);
  assert.deepEqual(suggestModels(savedFalsePositives(few), few), []);
});

test('verdicts given in the current session count, through the trace steps of the finding', (context) => {
  const source = [
    "import { toTenantPath } from './lib/urls';",
    'declare const app: any;',
    "app.get('/a', (req: any, res: any) => {",
    '  const target = toTenantPath(req.query.next);',
    '  res.redirect(target);',
    '});',
  ].join('\n');
  const directory = projectWith(context, { 'src/routes.ts': source, 'src/lib/urls.ts': helper });
  const finding = (id: number) => ({
    id: `f${id}`,
    ruleId: 'open-redirect',
    file: 'src/routes.ts',
    line: 5,
    message: 'm',
    trace: [{ file: 'src/routes.ts', line: 4, text: 'const target = toTenantPath(req.query.next);' }],
  });
  // Three findings on distinct lines of one file share the same helper in their trace.
  const lines = [0, 1, 2].map((offset) => ({ ...finding(offset), line: 5 + offset * 100 }));
  const report = { security: { findings: lines } };
  assert.deepEqual(
    buildTriage(report, { checkers: ['sec'], includeReviewFirst: true, fileBase: directory }).modelSuggestions,
    [],
  );
  const triage = buildTriage(report, {
    checkers: ['sec'],
    includeReviewFirst: true,
    fileBase: directory,
    falsePositiveIds: new Set(['f0', 'f1', 'f2']),
  });
  assert.equal(triage.modelSuggestions[0]?.entry.export, 'toTenantPath');
});

test('verdicts stats prints the suggestion and its JSON carries it', (context) => {
  const directory = projectWith(context, { 'src/routes.ts': threeRoutes, 'src/lib/urls.ts': helper });
  saveReviewOutcomes(directory, [falsePositive(4), falsePositive(5), falsePositive(6)]);
  const original = process.cwd();
  const lines: string[] = [];
  const log = console.log;
  console.log = (line: string) => lines.push(line);
  process.chdir(directory);
  try {
    runAgentVerdicts(['stats']);
    runAgentVerdicts(['stats', '--json']);
  } finally {
    process.chdir(original);
    console.log = log;
  }
  assert.match(lines[0], /Suggested security\.models entry/);
  assert.equal(JSON.parse(lines[1]).modelSuggestions[0].entry.module, './src/lib/urls');
});

test('a helper reached only through a same-named variable elsewhere, or a shadowed import, suggests nothing', (context) => {
  const cleanupHelper = 'export function cleanup() { return "/"; }\n';
  const source = [
    "import { cleanup } from './lib/urls';",
    'declare const app: any;',
    'function unrelated() { const target = cleanup(); return target; }',
    ...[0, 1, 2].map((index) => `function go${index}(res: any, target: string) { res.redirect(target); }`),
    ...[0, 1, 2].map(
      (index) => `app.get('/s${index}', (req: any, res: any, cleanup: any) => res.redirect(cleanup(req.query.next)));`,
    ),
  ].join('\n');
  const directory = projectWith(context, { 'src/routes.ts': source, 'src/lib/urls.ts': cleanupHelper });
  const lines = [4, 5, 6, 7, 8, 9];
  saveReviewOutcomes(
    directory,
    lines.map((line) => falsePositive(line)),
  );
  assert.deepEqual(suggestModels(savedFalsePositives(directory), directory), []);
});
