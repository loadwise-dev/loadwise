import test from 'node:test';
import assert from 'node:assert/strict';
import { archivedCopies, sourceContext } from '../../../lib/maintainability/analysis/snapshot-context.js';
import { defaultLimits } from '../../../lib/maintainability/quality/limits.js';
import { scanChangedFiles } from '../../../lib/maintainability/scan-changed.js';
import { scan } from '../../../lib/maintainability/scan.js';
import { tempProject } from '../../shared/temp-project.js';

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

const flowRules = ['high-branch-complexity', 'deep-control-flow'];
const attribution = '# MIT License\n\nCopyright (c) 2026 Pixel Point\n';

test('vendored flow context needs local attribution or a minified filename', (context) => {
  const licenseFiles = ['vendor', 'vendors', 'third-party', 'third_party'].map(
    (folder) => `src/${folder}/interactive-dither/LICENSE.txt`,
  );
  const root = tempProject(context, {
    ...Object.fromEntries(licenseFiles.map((file) => [file, attribution])),
    'LICENSE.txt': attribution,
    'src/vendors/LICENSE.txt': attribution,
    'src/vendors/PublishedAdapter/package.json': '{"name":"owned-adapter"}',
    'src/vendors/PublishedAdapter/LICENSE.txt': attribution,
    'src/vendors/Unknown/NOTICE.txt': 'This package includes both internal and external software.',
    'src/vendors/Oversized/NOTICE.txt': attribution + ' '.repeat(8 * 1024),
    'src/vendor-adapter/LICENSE.txt': attribution,
  });
  const contextual = [
    ...licenseFiles.map((file) => file.replace('LICENSE.txt', 'effect.js')),
    'public/assets/library.min.js',
  ];
  const maintained = [
    'src/vendors/GoogleGemini/actions/text/message.operation.ts',
    'src/vendor/owned-adapter/effect.js',
    'src/vendors/collection-entry.ts',
    'src/vendors/PublishedAdapter/index.ts',
    'src/vendors/Unknown/index.ts',
    'src/vendors/Oversized/index.ts',
    'src/vendor-adapter/effect.js',
  ];
  function reason(file: string, ruleId: string) {
    return sourceContext({ file, ruleId, message: 'fixture' }, new Set(), new Set(), root);
  }
  for (const ruleId of flowRules) {
    for (const file of contextual) assert.match(reason(file, ruleId) ?? '', /vendored/i, file);
    for (const file of maintained) assert.equal(reason(file, ruleId), undefined, file);
  }
  for (const ruleId of ['duplicate-implementation', 'query-mutates-state', 'folder-boundary'])
    for (const file of contextual) assert.equal(reason(file, ruleId), undefined, file);
});

test('whole-project and changed scans keep owned provider flow advice in default output', async (context) => {
  const provider = 'src/vendors/Provider/message.operation.ts';
  const licensed = 'src/vendor/interactive-dither/effect.js';
  const source = `export function execute(first, second, third) {
    if (first) {
      if (second) {
        if (third) return 1;
      }
    }
    return 0;
  }`;
  const root = tempProject(context, {
    [provider]: source,
    [licensed]: source,
    'src/vendor/interactive-dither/LICENSE.txt': attribution,
  });
  const policy = {
    exclude: [],
    boundaries: [],
    placement: [],
    limits: { ...defaultLimits, maxDepth: 2, maxComplexity: 3 },
  };
  for (const report of [await scan(root, policy), await scanChangedFiles(root, policy, [provider, licensed])]) {
    for (const ruleId of flowRules) {
      const ownedFinding = report.findings.find((finding) => finding.file === provider && finding.ruleId === ruleId);
      const licensedFinding = report.findings.find((finding) => finding.file === licensed && finding.ruleId === ruleId);
      assert.ok(ownedFinding, ruleId);
      assert.equal(ownedFinding.contextualReason, undefined);
      assert.match(licensedFinding?.contextualReason ?? '', /vendored/i, ruleId);
    }
  }
});
