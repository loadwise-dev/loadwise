import assert from 'node:assert/strict';
import test from 'node:test';
import { splitByTypeErrors } from '../../../lib/shared/fix/fix-type-split.js';
import type { FixableFinding } from '../../../lib/shared/types/fix-run.js';

type NamedFix = FixableFinding & { id: string; file: string };

function fixIn(id: string, ...files: string[]): NamedFix {
  return {
    id,
    ruleId: 'example',
    checker: 'rel',
    file: files[0],
    line: 1,
    message: id,
    fix: { changes: files.map((file) => ({ file, line: 1, before: 'old', after: id })) },
  };
}

// Stands in for the type check: a file is refused while a bad fix edits it, with the first one's error.
function splitWith(findings: readonly NamedFix[], isBad: (id: string) => boolean) {
  const filesOf = (finding: FixableFinding) => finding.fix.changes.map(({ file }) => file);
  let checks = 0;
  const check = (candidates: readonly FixableFinding[]) => {
    checks++;
    const reasons = new Map<string, string>();
    for (const { id = '', file = '' } of candidates)
      if (isBad(id) && !reasons.has(file)) reasons.set(file, `error of ${id}`);
    return reasons;
  };
  const refusals = check(findings);
  checks = 0;
  const split = splitByTypeErrors(findings, refusals, { filesOf, check });
  assert.ok(split);
  return { ...split, checks };
}

const ids = (findings: readonly { id?: string }[]) => findings.map(({ id }) => id);

test('one bad fix among many in a file is found by halving', () => {
  const findings = Array.from({ length: 128 }, (_, index) => fixIn(String(index), 'many.ts'));
  const { kept, refused, checks } = splitWith(findings, (id) => id === '77');
  assert.deepEqual(ids(kept), ids(findings.filter(({ id }) => id !== '77')));
  assert.deepEqual(
    refused.map(({ finding, reason }) => [finding.id, reason]),
    [['77', 'error of 77']],
  );
  assert.ok(checks <= 14, `${checks} checks`);
});

test('refused files are split together, not one after another', () => {
  const findings = Array.from({ length: 50 }, (_, file) => [
    fixIn(`good-${file}`, `${file}.ts`),
    fixIn(`bad-${file}`, `${file}.ts`),
  ]).flat();
  const { kept, refused, checks } = splitWith(findings, (id) => id.startsWith('bad'));
  assert.equal(kept.length, 50);
  assert.ok(refused.every(({ finding, reason }) => reason === `error of ${finding.id}`));
  assert.ok(checks <= 16, `${checks} checks`);
});

test('a refused fix of two files leaves the other fixes of both', () => {
  const findings = [fixIn('left', 'left.ts'), fixIn('both', 'left.ts', 'right.ts'), fixIn('right', 'right.ts')];
  const { kept, refused } = splitWith(findings, (id) => id === 'both');
  assert.deepEqual(ids(kept), ['left', 'right']);
  assert.deepEqual(ids(refused.map(({ finding }) => finding)), ['both']);
});

test('a file full of bad fixes stops the checks and says which fixes were not checked alone', () => {
  const findings = Array.from({ length: 200 }, (_, index) => fixIn(String(index), 'many.ts'));
  const { kept, refused, checks } = splitWith(findings, () => true);
  assert.deepEqual(kept, []);
  assert.equal(refused.length, findings.length);
  assert.ok(checks <= 64, `${checks} checks`);
  const limitReason = refused.at(-1)?.reason ?? '';
  assert.match(limitReason, /not checked on its own/);
  // Another run would check the same fixes in the same order and stop at the same place.
  assert.doesNotMatch(limitReason, /run the fix again/);
});

test('two fixes that fail only together keep the first', () => {
  const findings = ['one', 'left', 'three', 'right'].map((id) => fixIn(id, 'pair.ts'));
  const filesOf = () => ['pair.ts'];
  const check = (candidates: readonly FixableFinding[]) => {
    const present = ids(candidates);
    return new Map(present.includes('left') && present.includes('right') ? [['pair.ts', 'type error']] : []);
  };
  const split = splitByTypeErrors(findings, check(findings), { filesOf, check });
  assert.deepEqual(ids(split?.kept ?? []), ['one', 'left', 'three']);
  assert.deepEqual(ids((split?.refused ?? []).map(({ finding }) => finding)), ['right']);
});

test('a fix is not refused for an error that a refused fix of another file causes', () => {
  const findings = [fixIn('innocent', 'route.ts'), fixIn('cause', 'reader.ts')];
  const filesOf = ({ file = '' }: FixableFinding) => [file];
  const check = (candidates: readonly FixableFinding[]) => {
    const present = ids(candidates);
    if (!present.includes('cause')) return new Map<string, string>();
    // The unedited route.ts has the error too, which no fix of the part can be blamed for.
    if (!present.includes('innocent')) return undefined;
    return new Map([
      ['route.ts', 'error of cause'],
      ['reader.ts', 'error of cause'],
    ]);
  };
  assert.equal(splitByTypeErrors(findings, check(findings) ?? new Map(), { filesOf, check }), undefined);
});

test('an error that stays without the fixes of its file is not blamed on them', () => {
  const findings = [fixIn('innocent', 'route.ts'), fixIn('cause', 'reader.ts')];
  const split = splitByTypeErrors(findings, new Map([['route.ts', 'type error']]), {
    filesOf: ({ file = '' }) => [file],
    check: () => undefined,
  });
  assert.equal(split, undefined);
});

test('fixes are not refused for an error of two fixes accepted together', () => {
  const findings = [
    ...['route-first', 'route-bad', 'annotates', 'route-next', 'route-last'].map((id) => fixIn(id, 'route.ts')),
    ...['reader-bad', 'reader-next', 'reader-third', 'returns-text', 'reader-last'].map((id) => fixIn(id, 'reader.ts')),
  ];
  const check = (candidates: readonly FixableFinding[]) => {
    const present = ids(candidates);
    const reasons = new Map<string, string>();
    if (present.includes('route-bad')) reasons.set('route.ts', 'error of route-bad');
    else if (present.includes('annotates') && present.includes('returns-text'))
      reasons.set('route.ts', 'error of annotates and returns-text');
    if (present.includes('reader-bad')) reasons.set('reader.ts', 'error of reader-bad');
    return reasons;
  };
  const split = splitByTypeErrors(findings, check(findings), { filesOf: ({ file = '' }) => [file], check });
  assert.ok(!split?.refused.some(({ finding }) => finding.id === 'route-last'));
});

test('a fix is not refused for the error of another file when its own file has wrong fixes too', () => {
  const findings = [
    ...['route-first', 'innocent', 'route-bad'].map((id) => fixIn(id, 'route.ts')),
    ...['reader-bad', 'breaks-both', 'reader-good'].map((id) => fixIn(id, 'reader.ts')),
    fixIn('route-last-bad', 'route.ts'),
  ];
  const check = (candidates: readonly FixableFinding[]) => {
    const present = ids(candidates);
    const reasons = new Map<string, string>();
    if (['route-bad', 'route-last-bad', 'breaks-both'].some((id) => present.includes(id)))
      reasons.set('route.ts', 'type error');
    if (['reader-bad', 'breaks-both'].some((id) => present.includes(id))) reasons.set('reader.ts', 'type error');
    return reasons;
  };
  const split = splitByTypeErrors(findings, check(findings), { filesOf: ({ file = '' }) => [file], check });
  assert.ok(!split?.refused.some(({ finding }) => finding.id === 'innocent'));
});
