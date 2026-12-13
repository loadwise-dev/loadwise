import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import test, { type TestContext } from 'node:test';
import { scan } from '../../../lib/maintainability/scan.js';
import { defaultLimits } from '../../../lib/maintainability/quality/limits.js';
import { tempProject, type ProjectFiles } from '../../shared/temp-project.js';

const lesson = 'assets/code-exercises';
const exercise = `${lesson}/selection_1.ts`;

const duplicate = `export function recommendation(value: number[]) {
  const relevant = value.filter((item) => item > 20);
  const sorted = relevant.sort((first, second) => first - second);
  const score = sorted.reduce((total, item) => total + item, 0);
  if (score < 200) return { score, qualified: false };
  return { score, qualified: true };
}`;

const reader = `
import fs from 'node:fs';
const directory = 'assets/code-exercises';
export function exerciseTexts() {
  const names = fs.readdirSync(directory);
  const texts: string[] = [];
  for (const name of names) {
    if (name.startsWith('selection_')) {
      texts.push(fs.readFileSync(\`\${directory}/\${name}\`).toString());
    }
  }
  return texts;
}
export function exerciseMetadata(name: string) {
  return fs.readFileSync('./assets/code-exercises/' + name + '.info.yml', 'utf8');
}
`;

const packager = `
import { createRequire } from 'node:module';
import { execSync } from 'node:child_process';
import path from 'node:path';
const require = createRequire(import.meta.url);
const globalRoot = execSync('npm root -g', { encoding: 'utf8' }).trim();
export const archive = require(path.join(globalRoot, 'archiver'));
`;

interface DuplicateFixture {
  directory?: string;
  config?: string | false;
  extension?: 'ts' | 'js';
  linkedRoot?: boolean;
  limitedScope?: boolean;
  duringAnalysis?: (root: string) => void;
}

async function duplicateIn(
  context: TestContext,
  overrides: ProjectFiles = {},
  {
    directory = lesson,
    config = 'tsconfig.json',
    extension = 'ts',
    linkedRoot = false,
    limitedScope = false,
    duringAnalysis,
  }: DuplicateFixture = {},
) {
  const implementation = extension === 'ts' ? duplicate : duplicate.replace(': number[]', '');
  const fixture = tempProject(context, {
    ...(config && { [config]: JSON.stringify({ exclude: [`${directory}/**`] }) }),
    [`routes/selection.${extension}`]: implementation,
    [`${directory}/selection_1.${extension}`]: implementation,
    [`${directory}/selection_2_correct.${extension}`]: implementation,
    [`${directory}/selection.info.yml`]:
      'fixes:\n  - id: 1\n    explanation: First answer\n  - id: 2\n    explanation: Second answer\n',
    'routes/exercise-texts.ts': reader.replaceAll(lesson, directory),
    'routes/use-exercise-texts.ts':
      "import { exerciseTexts } from './exercise-texts'; export const texts = exerciseTexts();",
    'scripts/package.mjs': packager,
    ...overrides,
  });
  let root = fixture;
  if (linkedRoot) {
    root = path.join(tempProject(context), 'project');
    fs.symlinkSync(fixture, root, 'junction');
  }
  let pendingChange = duringAnalysis;
  const report = await scan(
    root,
    {
      exclude: [],
      boundaries: [],
      placement: [],
      limits: defaultLimits,
      limitsFor: (file) => {
        if (file === `${directory}/selection_1.${extension}` && pendingChange) {
          const change = pendingChange;
          pendingChange = undefined;
          change(root);
        }
        return defaultLimits;
      },
    },
    { parallelFrom: Infinity, ...(limitedScope && { inScope: () => true }) },
  );
  const group = report.findings.find((finding) => finding.ruleId === 'duplicate-implementation');
  assert.ok(group);
  return group;
}

test('duplicate teaching variants corroborated by metadata and an actual text reader are contextual', async (context) => {
  const finding = await duplicateIn(context);
  assert.match(finding.contextualReason ?? '', /exercise variants/);
  assert.ok(Array.isArray(finding.related));
  assert.equal(finding.related.length, 2);
});

test('only globs consuming exercise sources prevent exercise context', async (context) => {
  const unrelated = await duplicateIn(context, {
    'main.ts': "export const routes = import.meta.glob('./routes/*.ts');",
  });
  assert.match(unrelated.contextualReason ?? '', /exercise variants/);
  const consumed = await duplicateIn(context, {
    'main.ts': "export const lessons = import.meta.glob('./assets/**/*.ts');",
  });
  assert.equal(consumed.contextualReason, undefined);
});

test('exercise context stays actionable when an importer appears or changes during analysis', async (context) => {
  const importer = 'routes/new-importer.ts';
  const importsVariant = `import { recommendation } from '../${exercise}'; recommendation([]);`;
  const duringAnalysis = (root: string) => fs.writeFileSync(path.join(root, importer), importsVariant);
  const importerStates: ProjectFiles[] = [{}, { [importer]: 'export const marker = true;' }];
  for (const overrides of importerStates) {
    const finding = await duplicateIn(context, overrides, { duringAnalysis });
    assert.equal(finding.contextualReason, undefined);
  }
});

test('exercise context requires a stable compiler configuration and a complete scan', async (context) => {
  const config = 'tsconfig.json';
  const excludesVariants = JSON.stringify({ exclude: [`${lesson}/**`] });
  const changed = await duplicateIn(
    context,
    { [config]: JSON.stringify({ include: [`${lesson}/**/*`] }) },
    { duringAnalysis: (root) => fs.writeFileSync(path.join(root, config), excludesVariants) },
  );
  assert.equal(changed.contextualReason, undefined);
  assert.equal((await duplicateIn(context, {}, { limitedScope: true })).contextualReason, undefined);
});

test('ordinary duplicate review remains when a variant is used, executable, or not corroborated', async (context) => {
  const cases: ProjectFiles[] = [
    { 'routes/run.ts': `import { recommendation } from '../${exercise}'; recommendation([]);` },
    { 'routes/load.ts': `export const call = (name: string) => import(\`../${lesson}/\${name}\`);` },
    { 'routes/load.ts': 'export const call = (name: string) => import(`file:///tmp/exercises/${name}`);' },
    { 'routes/load.ts': 'export const call = (name: string) => import("C:/exercises/" + name + ".ts");' },
    { 'routes/load.ts': `module.require('../${exercise}');` },
    {
      'routes/load.ts': `import { createRequire as makeRequire } from 'node:module';
        const load = makeRequire(import.meta.url); load('../${exercise}');`,
    },
    { 'routes/reference.ts': `/// <reference path="../${exercise}" />\nexport const marker = 1;` },
    { 'package.json': JSON.stringify({ private: true, scripts: { example: `node ${exercise}` } }) },
    { [exercise]: '#!/usr/bin/env node\n' + duplicate },
    { 'scripts/package.mjs': packager.replace('npm root -g', 'pwd') },
    { 'scripts/package.mjs': packager.replace('archiver', '../selection_1') },
    { 'scripts/package.mjs': packager.replace('archiver', 'selection_1') },
    { 'routes/exercise-texts.ts': reader.replace('node:fs', './custom-fs') },
    { 'routes/exercise-texts.ts': reader.replace('readFileSync', 'existsSync') },
    { 'routes/exercise-texts.ts': reader.replace('selection_', 'unrelated_') },
    { 'routes/exercise-texts.ts': reader.replace('export function exerciseTexts()', 'function exerciseTexts()') },
    { 'routes/exercise-texts.ts': reader.replace('texts.push(fs.', 'void (fs.') },
    { 'routes/exercise-texts.ts': reader.replace("name.startsWith('selection_')", 'extraCheck(name)') },
    { [`${lesson}/selection.info.yml`]: 'fixes:\n  - id: 1\n    explanation: First answer\n' },
    { [`${lesson}/selection_3.ts`]: 'export function broken(' },
    { 'tsconfig.json': JSON.stringify({ include: [`${lesson}/**/*`] }) },
    { 'tsconfig.extra.json': JSON.stringify({ files: [exercise] }) },
    {
      'package.json': JSON.stringify({ private: true, scripts: { build: 'tsc --project="compiler profile.json"' } }),
      'compiler profile.json': JSON.stringify({ files: [exercise] }),
    },
    {
      'package.json': JSON.stringify({ private: true, scripts: { build: 'tsc -p $COMPILER_CONFIG' } }),
    },
  ];
  for (const overrides of cases) assert.equal((await duplicateIn(context, overrides)).contextualReason, undefined);
});

test('Node UTF-8 reader forms and a canonical project root preserve contextual duplicate evidence', async (context) => {
  const forms = [
    reader.replace("import fs from 'node:fs'", "import * as fs from 'fs'"),
    reader.replace("import fs from 'node:fs'", "import fs from 'fs'").replace('.toString()', ".toString('utf8')"),
    reader.replace('.toString()', '').replace('${name}`)', "${name}`, 'utf-8')"),
  ];
  for (const source of forms) {
    const finding = await duplicateIn(context, { 'routes/exercise-texts.ts': source }, { linkedRoot: true });
    assert.match(finding.contextualReason ?? '', /exercise variants/);
  }
});

test('a root jsconfig can prove source membership, while a project without compiler roots stays actionable', async (context) => {
  const finding = await duplicateIn(context, {}, { config: 'jsconfig.json', extension: 'js' });
  assert.match(finding.contextualReason ?? '', /exercise variants/);
  assert.equal((await duplicateIn(context, {}, { config: false, extension: 'js' })).contextualReason, undefined);
});

test('two implementations in one documented file count as one variant', async (context) => {
  const finding = await duplicateIn(context, {
    [exercise]: duplicate + '\n' + duplicate.replace('recommendation', 'alternate'),
    [`${lesson}/selection_2_correct.ts`]: 'export const example = false;',
  });
  assert.equal(finding.contextualReason, undefined);
});

test('skipped siblings need structured metadata even when a quoted explanation wraps at column one', async (context) => {
  const skipped = `${lesson}/selection_extra_1.ts`;
  const manifest = `${lesson}/selection_extra.info.yml`;
  const wrapped = 'fixes:\n  - id: 1\n    explanation: "First line.\nContinuation with a link https://example.com."\n';
  const candidates = { [skipped]: 'export function broken(' };
  assert.match(
    (await duplicateIn(context, { ...candidates, [manifest]: wrapped })).contextualReason ?? '',
    /exercise variants/,
  );
  for (const invalid of [
    wrapped.replace('id: 1', 'id: 2'),
    wrapped + 'malformed: [\n',
    wrapped.replace('Continuation', '# Continuation'),
  ]) {
    assert.equal((await duplicateIn(context, { ...candidates, [manifest]: invalid })).contextualReason, undefined);
  }
});

test('framework and tooling entries remain executable even when the exercise reader covers their folder', async (context) => {
  const manifest = { 'package.json': JSON.stringify({ private: true, dependencies: { next: '1.0.0' } }) };
  for (const directory of ['app/code-exercises', 'scripts/code-exercises']) {
    assert.equal((await duplicateIn(context, manifest, { directory })).contextualReason, undefined);
  }
  assert.match(
    (await duplicateIn(context, manifest, { directory: 'assets/static/code-exercises' })).contextualReason ?? '',
    /exercise variants/,
  );
});

test('workspace fallback imports consume a documented variant without installed links', async (context) => {
  const directory = 'packages/lesson/assets/exercises';
  const finding = await duplicateIn(
    context,
    {
      'packages/lesson/package.json': JSON.stringify({ name: '@examples/lesson', private: true }),
      'routes/workspace.ts': "import { recommendation } from '@examples/lesson/assets/exercises/selection_1';",
    },
    { directory },
  );
  assert.equal(finding.contextualReason, undefined);
});
