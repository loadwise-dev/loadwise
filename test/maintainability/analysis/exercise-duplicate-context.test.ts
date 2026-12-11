import assert from 'node:assert/strict';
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

async function duplicateIn(context: TestContext, overrides: ProjectFiles = {}) {
  const root = tempProject(context, {
    'tsconfig.json': JSON.stringify({ exclude: [`${lesson}/**`] }),
    'routes/selection.ts': duplicate,
    [exercise]: duplicate,
    [`${lesson}/selection_2_correct.ts`]: duplicate,
    [`${lesson}/selection.info.yml`]:
      'fixes:\n  - id: 1\n    explanation: First answer\n  - id: 2\n    explanation: Second answer\n',
    'routes/exercise-texts.ts': reader,
    'scripts/package.mjs': packager,
    ...overrides,
  });
  const report = await scan(root, { exclude: [], boundaries: [], placement: [], limits: defaultLimits });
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

test('ordinary duplicate review remains when a variant is used, executable, or not corroborated', async (context) => {
  const cases: ProjectFiles[] = [
    { 'routes/run.ts': `import { recommendation } from '../${exercise}'; recommendation([]);` },
    { 'routes/load.ts': `export const call = (name: string) => import(\`../${lesson}/\${name}\`);` },
    { 'package.json': JSON.stringify({ private: true, scripts: { example: `node ${exercise}` } }) },
    { [exercise]: '#!/usr/bin/env node\n' + duplicate },
    { 'scripts/package.mjs': packager.replace('npm root -g', 'pwd') },
    { 'scripts/package.mjs': packager.replace('archiver', '../selection_1') },
    { 'scripts/package.mjs': packager.replace('archiver', 'selection_1') },
    { 'routes/exercise-texts.ts': reader.replace('node:fs', './custom-fs') },
    { 'routes/exercise-texts.ts': reader.replace('readFileSync', 'existsSync') },
    { [`${lesson}/selection.info.yml`]: 'fixes:\n  - id: 1\n    explanation: First answer\n' },
    { 'tsconfig.json': JSON.stringify({ include: [`${lesson}/**/*`] }) },
    { 'tsconfig.extra.json': JSON.stringify({ files: [exercise] }) },
  ];
  for (const overrides of cases) assert.equal((await duplicateIn(context, overrides)).contextualReason, undefined);
});
