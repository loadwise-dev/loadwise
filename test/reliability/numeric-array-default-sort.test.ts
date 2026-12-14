import assert from 'node:assert/strict';
import { test } from 'node:test';
import { analyzeFile } from '../../lib/reliability/analyze.js';
import { checkDefaultNumericSorts } from '../../lib/reliability/default-numeric-sort.js';
import { withProgram } from '../performance/helpers.js';
import type { Finding } from '../../lib/shared/types.js';

function lint(source: string): Finding[] {
  return withProgram(source, {}, analyzeFile);
}

test('default numeric sort reports contextual advice only for proven arrays without a comparator', () => {
  const findings = lint(`/// <reference lib="es2023.array" />
    function rank(scores: number[], readonlyScores: readonly number[], mixedScores: (string | number)[],
      labels: string[], unspecific: unknown[], typedScores: Int16Array, custom: { sort(): number[] }) {
      scores.sort();
      readonlyScores.toSorted();
      scores.sort((left, right) => left - right);
      mixedScores.sort();
      labels.sort();
      unspecific.sort();
      typedScores.sort();
      custom.sort();
      scores.toSorted((left, right) => right - left);
      typedScores.toSorted();
      scores.sort?.();
      const maybeScores: number[] | undefined = Math.random() ? scores : undefined;
      maybeScores?.sort();
      maybeScores?.toSorted();
      maybeScores?.sort((left, right) => left - right);
      labels?.sort();
    }
  `).filter(({ ruleId }) => ruleId === 'numeric-array-default-sort');

  assert.deepEqual(
    findings.map(({ line, column }) => [line, column]),
    [
      [4, 14],
      [5, 22],
      [14, 14],
      [16, 20],
      [17, 20],
    ],
  );
  assert.ok(findings.every(({ contextualReason, fix }) => contextualReason && !fix));
});

test('default numeric sort skips vendored and generated sources', () => {
  const source = 'export function rank(scores: number[]) { return scores.sort(); }';
  const ruleIdsIn = (file: string) =>
    withProgram(source, {}, (program, sourceFile) =>
      checkDefaultNumericSorts(sourceFile, file, program.getTypeChecker()).map(({ ruleId }) => ruleId),
    );
  assert.deepEqual(ruleIdsIn('third_party/rank.ts'), []);
  assert.deepEqual(ruleIdsIn('src/compiled/rank.ts'), []);
  assert.deepEqual(ruleIdsIn('src/rank.ts'), ['numeric-array-default-sort']);
});
