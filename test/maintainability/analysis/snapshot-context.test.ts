import test from 'node:test';
import assert from 'node:assert/strict';
import { archivedCopies, sourceContext } from '../../../lib/maintainability/analysis/snapshot-context.js';

test('an archive needs an independent source counterpart and cannot hide a live duplicate pair', () => {
  const archive = 'handoffs/release/before/src/accounts.ts';
  const live = 'backend/src/accounts.ts';
  const absent = 'snapshots/release/after/src/missing.ts';
  const ordinary = 'features/before/src/accounts.ts';
  const copies = archivedCopies([archive, live, absent, ordinary]);
  assert.deepEqual([...copies], [archive]);
  const finding = { file: archive, ruleId: 'duplicate-implementation', message: 'fixture', related: [{ file: live }] };
  assert.ok(sourceContext(finding, copies, new Set()));
  finding.related.push({ file: ordinary });
  assert.equal(sourceContext(finding, copies, new Set()), undefined);
  assert.equal(
    sourceContext({ file: archive, ruleId: 'query-mutates-state', message: 'fixture' }, copies, new Set([archive])),
    undefined,
  );
});

test('test, seed and script sources are contextual for function-level rules only', () => {
  for (const file of [
    'test/helper.cjs',
    'src/users.spec.ts',
    'prisma/seed.ts',
    'seeds/bootstrap.ts',
    'scripts/run.ts',
    'db/users.seed.ts',
  ]) {
    assert.ok(
      sourceContext({ file, ruleId: 'high-branch-complexity', message: 'fixture' }, new Set(), new Set()),
      file,
    );
    assert.ok(sourceContext({ file, ruleId: 'query-mutates-state', message: 'fixture' }, new Set(), new Set()), file);
    assert.equal(
      sourceContext({ file, ruleId: 'dependency-cycle', message: 'fixture' }, new Set(), new Set()),
      undefined,
      file,
    );
  }
  assert.equal(
    sourceContext(
      { file: 'src/users.service.ts', ruleId: 'deep-control-flow', message: 'fixture' },
      new Set(),
      new Set(),
    ),
    undefined,
  );
});

test('only control-flow advisories are contextual in vendored sources', () => {
  const vendored = ['vendor', 'vendors', 'third-party', 'third_party'].map(
    (folder) => `src/${folder}/interactive-dither/effect.js`,
  );
  const maintained = 'src/vendor-adapter/effect.js';
  for (const ruleId of ['high-branch-complexity', 'deep-control-flow']) {
    for (const file of vendored)
      assert.match(sourceContext({ file, ruleId, message: 'fixture' }, new Set(), new Set()) ?? '', /vendored/i);
    assert.equal(sourceContext({ file: maintained, ruleId, message: 'fixture' }, new Set(), new Set()), undefined);
  }
  for (const ruleId of ['duplicate-implementation', 'query-mutates-state', 'folder-boundary']) {
    for (const file of vendored)
      assert.equal(sourceContext({ file, ruleId, message: 'fixture' }, new Set(), new Set()), undefined);
  }
});
