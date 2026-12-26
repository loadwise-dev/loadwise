import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import type { TestContext } from 'node:test';
import { packagePath } from '../../lib/shared/package-root.js';
import { tempDirectory } from './temp-project.js';
import { reviewFirstOptInConfig } from './show-review-first.js';

const cli = path.resolve(import.meta.dirname, '../../bin/loadwise.js');
const slow = fs.readFileSync(packagePath('examples/slow.ts'), 'utf8');
const validation =
  "import { ValidationPipe } from '@nestjs/common';\ndeclare const app: any;\napp.useGlobalPipes(new ValidationPipe());\n";
const nested = [
  'function pick(items, flag) {',
  '  let total = 0;',
  '  for (const item of items) {',
  '    if (item) {',
  '      if (flag || item.forced) {',
  '        if (item.value > 1) total += item.value;',
  '      }',
  '    }',
  '    total += 1;',
  '  }',
  '  return total;',
  '}',
  'module.exports = { pick };',
].join('\n');

function fixture(context: TestContext, performanceSource = slow) {
  const root = tempDirectory(context, 'loadwise-fix-selection-');
  fs.mkdirSync(path.join(root, 'maintainability,security'));
  const files = {
    'package.json': '{}',
    'loadwise.config.json': reviewFirstOptInConfig,
    'tsconfig.json': '{"files":["slow.ts","validation.ts"]}',
    'node_modules/@nestjs/common/index.d.ts': 'export declare class ValidationPipe { constructor(options?: object); }',
    'slow.ts': performanceSource,
    'nested.cjs': nested,
    'validation.ts': validation,
  };
  for (const [name, content] of Object.entries(files)) {
    const file = path.join(root, name);
    fs.mkdirSync(path.dirname(file), { recursive: true });
    fs.writeFileSync(file, content);
  }
  return {
    run: (...args: string[]) =>
      spawnSync(process.execPath, [cli, 'fix', ...args], {
        cwd: root,
        encoding: 'utf8',
        env: { ...process.env, LOADWISE_AGENT: '0' },
      }),
    read: (name: string) => fs.readFileSync(path.join(root, name), 'utf8'),
  };
}

test('a single checker applies its edits and leaves other checkers untouched', (context) => {
  const project = fixture(context);
  const result = project.run('--all', 'performance');
  assert.equal(result.status, 0, result.stdout + result.stderr);
  assert.notEqual(project.read('slow.ts'), slow);
  assert.match(result.stdout, /Review the changes and remaining findings/);
  assert.doesNotMatch(result.stdout, /loadwise fix --handoff/);
  assert.equal(project.read('nested.cjs'), nested);
  assert.equal(project.read('validation.ts'), validation);
});

test('a standalone preview leaves files intact and exact IDs can select one reviewed edit', (context) => {
  const project = fixture(context);
  const preview = project.run('--only', 'perf,sec', '--dry-run', '--json');
  assert.equal(preview.status, 0, preview.stderr);
  const { applied, pendingReview } = JSON.parse(preview.stdout);
  assert.ok(applied.length);
  const { id } = pendingReview.find(
    (finding: { ruleId: string }) => finding.ruleId === 'nest-validation-without-whitelist',
  );
  assert.equal(project.read('slow.ts'), slow);
  assert.equal(project.read('validation.ts'), validation);

  const textPreview = project.run('--only', 'sec', '--id', id, '--dry-run');
  assert.equal(textPreview.status, 0, textPreview.stderr);
  assert.match(textPreview.stdout, /^  validation\.ts:\d+  sec\/nest-validation-without-whitelist  #/m);
  assert.ok(textPreview.stdout.includes('npx loadwise fix --only sec --id ' + id));
  assert.match(textPreview.stdout, /^Preview: 1 proposed fix in 1 file/m);
  assert.doesNotMatch(textPreview.stdout, /^Fixed[: ]/m);
  assert.equal(project.read('validation.ts'), validation);
  const unknown = project.run('--only', 'sec', '--id', id + ',missing-id');
  assert.equal(unknown.status, 2);
  assert.match(unknown.stderr, /missing-id/);
  assert.equal(project.read('validation.ts'), validation);

  const result = project.run('--only', 'perf,sec', '--id', id, '--id', id, '--json');
  assert.equal(result.status, 0, result.stderr);
  assert.deepEqual(
    JSON.parse(result.stdout).applied.map((finding: { id: string }) => finding.id),
    [id],
  );
  assert.match(project.read('validation.ts'), /whitelist:\s*true/);
  assert.equal(project.read('slow.ts'), slow);

  const stale = project.run('--only', 'sec', '--id', id);
  assert.equal(stale.status, 2);
  assert.match(stale.stderr, /absent from the selected scan/);
});

test('space-separated names skip unselected changes and keep reviewed edits opt-in', (context) => {
  const project = fixture(context);
  const result = project.run('--yes', 'performance', 'security');
  assert.equal(result.status, 0, result.stdout + result.stderr);
  assert.notEqual(project.read('slow.ts'), slow);
  assert.equal(project.read('nested.cjs'), nested);
  assert.equal(project.read('validation.ts'), validation);
  assert.match(result.stdout, /nest-validation-without-whitelist/);
});

test('mixed comma-separated and positional names apply edits across all three selected checkers', (context) => {
  const project = fixture(context);
  const result = project.run('--all', 'maintainability,security', 'performance');
  assert.equal(result.status, 0, result.stdout + result.stderr);
  assert.notEqual(project.read('slow.ts'), slow);
  assert.notEqual(project.read('nested.cjs'), nested);
  assert.match(project.read('validation.ts'), /whitelist:\s*true/);
});

test('an unknown category mixed with valid categories fails before writing any edits', (context) => {
  const project = fixture(context);
  const result = project.run('--all', 'performance', 'spelling-error');
  assert.equal(result.status, 2, result.stdout + result.stderr);
  assert.equal(project.read('slow.ts'), slow);
  assert.equal(project.read('nested.cjs'), nested);
  assert.equal(project.read('validation.ts'), validation);
});

test('an empty rule selection cannot widen an automatic fix to every rule', (context) => {
  const project = fixture(context);
  const result = project.run('--apply', '--only', 'perf', '--rule=array-repeated-membership,');
  assert.equal(result.status, 2, result.stdout + result.stderr);
  assert.match(result.stderr, /nonempty rule ID/);
  assert.equal(project.read('slow.ts'), slow);
});

test('the preview apply command carries the original scope, review mode and recipe options', (context) => {
  const project = fixture(context);
  const preview = project.run(
    '--all',
    '--only',
    'perf',
    '--dry-run',
    '--rule',
    'array-repeated-membership',
    '--recipe',
    'verified-private-types',
    '--no-format',
    '--no-comments',
    '--no-verify-types',
    '--json',
  );
  assert.equal(preview.status, 0, preview.stderr);
  assert.equal(project.read('slow.ts'), slow);
  const report = JSON.parse(preview.stdout);
  assert.ok(report.changedFiles);
  assert.ok(
    report.instructions.endsWith(
      'npx loadwise fix --all --only perf --rule array-repeated-membership --recipe verified-private-types --no-format --no-comments --no-verify-types --json',
    ),
  );
  const conflict = project.run('--apply', '--handoff');
  assert.equal(conflict.status, 2);
  assert.match(conflict.stderr, /--handoff is read-only/);
  assert.equal(project.read('slow.ts'), slow);
});

test('a rule filter without a checker list scans only the checker that owns the rule', (context) => {
  const project = fixture(context);
  const preview = project.run('--dry-run', '--rule', 'array-repeated-membership', '--no-format');
  assert.equal(preview.status, 0, preview.stdout + preview.stderr);
  assert.match(preview.stdout, /^Checkers: perf$/m);
  assert.match(preview.stdout, /perf\/array-repeated-membership/);
  assert.equal(project.read('slow.ts'), slow);
});

test('a reviewed safe fix retains its safety tier but still needs individual approval', (context) => {
  const reviewed = slow.replace(
    '  return names.reduce',
    '  // loadwise-reviewed reduce-copy-accumulator -- small fixture\n  return names.reduce',
  );
  const project = fixture(context, reviewed);
  const options = ['--only', 'perf', '--rule', 'reduce-copy-accumulator', '--all-findings', '--json'];
  const bulk = project.run(...options, '--all', '--unsafe-fixes');
  assert.equal(bulk.status, 0, bulk.stderr);
  const { applied, pendingReview } = JSON.parse(bulk.stdout);
  assert.deepEqual(applied, []);
  assert.equal(project.read('slow.ts'), reviewed);
  assert.equal(pendingReview.length, 1);
  const [{ id, fix }] = pendingReview;
  assert.equal(fix.safety, 'safe');
  assert.equal(Boolean(fix.requiresReview), false);
  assert.equal(fix.requiresExplicitSelection, true);
  const selected = project.run(...options, '--id', id);
  assert.equal(selected.status, 0, selected.stderr);
  assert.equal(JSON.parse(selected.stdout).applied[0].id, id);
  assert.match(project.read('slow.ts'), /labels\.push\(name\)/);
});

test('fixes carry a safety tier; --apply writes safe fixes and --unsafe-fixes also writes unsafe ones', (context) => {
  const project = fixture(context);
  const preview = JSON.parse(project.run('--only', 'perf', '--dry-run', '--json').stdout);
  const fixes = [...preview.applied, ...preview.pendingReview].map((finding) => finding.fix);
  assert.ok(fixes.length > 0);
  for (const fix of fixes) {
    assert.ok(fix.safety === 'safe' || fix.safety === 'unsafe', JSON.stringify(fix));
    assert.equal(Boolean(fix.requiresReview), fix.safety === 'unsafe');
  }
  const safeOnly = project.run('--only', 'perf', '--apply', '--dry-run', '--json');
  const withUnsafe = project.run('--only', 'perf', '--apply', '--unsafe-fixes', '--dry-run', '--json');
  const safeReport = JSON.parse(safeOnly.stdout);
  const unsafeReport = JSON.parse(withUnsafe.stdout);
  assert.ok(safeReport.applied.every((finding: { fix: { safety: string } }) => finding.fix.safety === 'safe'));
  const ruleIds = (findings: { ruleId: string }[]) => findings.map(({ ruleId }) => ruleId).sort();
  assert.deepEqual(ruleIds(safeReport.applied), ['array-repeated-membership', 'reduce-copy-accumulator']);
  assert.deepEqual(ruleIds(safeReport.pendingReview), ['array-repeated-find']);
  assert.equal(safeReport.pendingReview[0].fix.safety, 'unsafe');
  assert.deepEqual(ruleIds(unsafeReport.applied), [
    'array-repeated-find',
    'array-repeated-membership',
    'reduce-copy-accumulator',
  ]);
  assert.deepEqual(unsafeReport.pendingReview, []);
  const text = project.run('--only', 'perf', '--dry-run');
  assert.match(text.stdout, /1 more fix available with --unsafe-fixes/);
  assert.equal(project.run('--unsafe-fixes', '--handoff').status, 2);
});
