import assert from 'node:assert/strict';
import path from 'node:path';
import { test } from 'node:test';
import { lint, withProgram } from './helpers.js';
import { scanWithFixes } from './site-fix-helpers.js';
import type { Finding, ProgramAdapter } from '../../lib/shared/types.js';
import { findSourceFile } from '../types/source-files.js';
import { reasonOf } from '../types/finding-reason.js';
import { analyzeFile } from '../../lib/performance/analyze.js';
import { packagePath } from '../../lib/shared/package-root.js';

const RULE = 'stream-pipe-unhandled-error';
const onBundledEngine = { skip: process.env.PERF_CHECK_TEST_NATIVE === '1' };

const header = [
  'declare const fs: { createReadStream(p: string): any };',
  'declare function zipFiles(): Promise<{ archive: any; complete: () => Promise<void> }>;',
].join('\n');

const pipeFindings = (source: string) =>
  lint(`${header}\n${source}`).filter((finding: Finding) => finding.ruleId === RULE);

test('skips pipes in test sources and fixtures while reporting the same pipe in production', onBundledEngine, () => {
  const source = `${header}\nexport function copy(res: any) { fs.createReadStream('a').pipe(res); }`;
  const paths = ['src/copy.test.ts', 'src/__fixtures__/copy.ts', 'src/copy.ts'];
  const reported = withProgram(
    'export {};',
    Object.fromEntries(paths.map((file) => [file, source])),
    (program: ProgramAdapter) =>
      paths.map((name) => {
        const file = findSourceFile(
          program,
          (candidate) => path.resolve(candidate.fileName) === packagePath('test/performance/virtual-project', name),
        );
        return analyzeFile(program, file).filter((finding) => finding.ruleId === RULE).length;
      }),
  );
  assert.deepEqual(reported, [0, 0, 1]);
});

test('marks an archive piped while its completion is awaited in try/catch contextual', () => {
  const reported = pipeFindings(
    [
      'export async function zip(res: any) {',
      '  const { archive, complete } = await zipFiles();',
      '  archive.pipe(res);',
      '  try { await complete(); } catch (error) { res.end(); }',
      '}',
    ].join('\n'),
  );
  assert.equal(reported.length, 1);
  assert.match(reasonOf(reported[0]), /completion function/);
});

test('keeps a plain stream pipe reported without context', () => {
  const reported = pipeFindings('export function send(res: any) { fs.createReadStream("a").pipe(res); }');
  assert.equal(reported.length, 1);
  assert.equal(reported[0].contextualReason, undefined);
});

test('keeps a completion function that is awaited outside try/catch non-contextual-by-completion', () => {
  const reported = pipeFindings(
    [
      'export async function zip(res: any) {',
      '  const { archive, complete } = await zipFiles();',
      '  archive.pipe(res);',
      '  await complete();',
      '}',
    ].join('\n'),
  );
  assert.equal(reported.length, 1);
  assert.doesNotMatch(reported[0].contextualReason ?? '', /completion function/);
});

test('offers no pipeline rewrite that would delete a comment between the streams', (context) => {
  const fixFor = (chain: string) =>
    scanWithFixes(context, {
      'src.ts': `import fs from 'node:fs';\nexport async function copy() {\n  ${chain};\n}`,
    }).findings.find((finding: Finding) => finding.ruleId === RULE)?.fix;
  assert.ok(fixFor("fs.createReadStream('a').pipe(fs.createWriteStream('b'))"));
  assert.equal(fixFor("fs.createReadStream('a')\n    // keep\n    .pipe(fs.createWriteStream('b'))"), undefined);
});
