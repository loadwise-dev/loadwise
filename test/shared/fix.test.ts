import assert from 'node:assert/strict';
import { execFileSync, spawnSync } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import { fileURLToPath } from 'node:url';
import { applyBulkFixes, runFix } from '../../lib/shared/fix.js';
import { renderFixPatch } from '../../lib/shared/fix/fix-patch.js';
import type { Finding } from '../../lib/shared/types.js';
import type { TestContext } from 'node:test';
import type { FixableFinding } from '../types/findings.js';
import type { FileMap } from '../types/project-files.js';
import { packagePath } from '../../lib/shared/package-root.js';
import { quoteArgument } from '../../lib/shared/system/shell-argument.js';
import { withReviewFirstOptIn } from './show-review-first.js';
import { tempDirectory } from './temp-project.js';

const bin = path.resolve(import.meta.dirname, '../../bin/loadwise.js');
const example = fs.readFileSync(packagePath('examples/slow.ts'), 'utf8');

function project(context: TestContext, files: FileMap) {
  const directory = tempDirectory(context, 'loadwise-combined-fix-');
  for (const [name, text] of Object.entries(withReviewFirstOptIn(files))) {
    const file = path.join(directory, name);
    fs.mkdirSync(path.dirname(file), { recursive: true });
    fs.writeFileSync(file, text);
  }
  const run = (...args: string[]) =>
    spawnSync(process.execPath, [bin, ...args], {
      cwd: directory,
      encoding: 'utf8',
      env: { ...process.env, LOADWISE_AGENT: '0' },
    });
  return { directory, run, read: (file: string) => fs.readFileSync(path.join(directory, file), 'utf8') };
}

function finding(file: string, line: number, before: string, after: string): FixableFinding {
  return {
    id: 'test',
    ruleId: 'test-rule',
    message: 'test message',
    fix: { changes: [{ file, line, before, after }] },
  };
}

test('configured resource budgets require selecting each fix by ID', (context) => {
  const outputRule = 'llm-call-without-max-tokens';
  const timeoutRule = 'pool-without-connection-timeout';
  const files = {
    'package.json': '{"type":"module","dependencies":{"openai":"1.0.0","pg":"1.0.0"}}',
    'tsconfig.json': '{"compilerOptions":{"module":"NodeNext","target":"ES2022","types":[]},"include":["*.ts"]}',
    'node_modules/openai/package.json': '{"name":"openai","type":"module","types":"index.d.ts"}',
    'node_modules/openai/index.d.ts':
      'export class Responses { create(options: { model: string; max_output_tokens?: number }): Promise<unknown>; }\n' +
      'export default class OpenAI { responses: Responses; }',
    'node_modules/pg/package.json': '{"name":"pg","types":"index.d.ts"}',
    'node_modules/pg/index.d.ts':
      'export class Pool { constructor(config: { max?: number; connectionTimeoutMillis?: number }); }',
    'loadwise.config.json': JSON.stringify({
      rules: {
        [outputRule]: { level: 'warn', options: { maxOutputTokens: 123 } },
        [timeoutRule]: { level: 'warn', options: { connectionTimeoutMillis: 2500 } },
      },
    }),
    'service.ts': [
      "import OpenAI from 'openai';",
      "import { Pool } from 'pg';",
      "export const summary = new OpenAI().responses.create({ model: 'm' });",
      'new Pool({ max: 2 });',
      '',
    ].join('\n'),
  };
  const { directory, run, read } = project(context, files);
  const args = [
    'fix',
    '--only',
    'perf,rel',
    '--rule',
    outputRule,
    '--rule',
    timeoutRule,
    '--no-comments',
    '--no-format',
  ];

  const bulk = run(...args, '--all', '--json');
  assert.equal(bulk.status, 0, bulk.stderr);
  assert.equal(read('service.ts'), files['service.ts']);
  const { applied, pendingReview }: { applied: Finding[]; pendingReview: Finding[] } = JSON.parse(bulk.stdout);
  assert.deepEqual(applied, []);
  assert.deepEqual(pendingReview.map(({ ruleId }) => ruleId).sort(), [outputRule, timeoutRule], bulk.stdout);
  assert.ok(pendingReview.every(({ fix }) => fix?.requiresReview && fix.requiresExplicitSelection));
  const expectedEdits = [
    [outputRule, [/max_output_tokens: 123/, /connectionTimeoutMillis/]],
    [timeoutRule, [/connectionTimeoutMillis: 2500/, /max_output_tokens/]],
  ] as const;
  for (const [ruleId, [expected, untouched]] of expectedEdits) {
    const finding = pendingReview.find((entry) => entry.ruleId === ruleId);
    assert.ok(finding?.id);
    const selected = project(context, files);
    const apply = selected.run(...args, '--id', finding.id, '--json');
    assert.equal(apply.status, 0, apply.stderr);
    assert.deepEqual(
      JSON.parse(apply.stdout).applied.map((finding: Finding) => finding.ruleId),
      [ruleId],
    );
    const after = selected.read('service.ts');
    assert.match(after, expected);
    assert.doesNotMatch(after, untouched);
    const rescan = selected.run(...args, '--all', '--json');
    assert.equal(rescan.status, 0, rescan.stderr);
    assert.deepEqual(
      JSON.parse(rescan.stdout).pendingReview.map((finding: Finding) => finding.ruleId),
      [ruleId === outputRule ? timeoutRule : outputRule],
    );
    assert.equal(selected.read('service.ts'), after);
  }

  const reviewedIds = pendingReview.map(({ id }) => {
    assert.ok(id);
    return id;
  });
  fs.writeFileSync(
    path.join(directory, 'loadwise.config.json'),
    files['loadwise.config.json'].replace('123', '127').replace('2500', '2800'),
  );
  const stale = run(...args, '--id', reviewedIds.join(','), '--json');
  assert.equal(stale.status, 2, stale.stderr + stale.stdout);
  assert.match(stale.stderr, /absent from the selected scan/);
  assert.equal(read('service.ts'), files['service.ts']);
});

test('patch export requires stdout to be redirected away from a terminal', async (context) => {
  const stdout = process.stdout;
  const previous = Object.getOwnPropertyDescriptor(stdout, 'isTTY');
  Object.defineProperty(stdout, 'isTTY', { configurable: true, value: true });
  context.after(() => {
    if (previous) Object.defineProperty(stdout, 'isTTY', previous);
    else Reflect.deleteProperty(stdout, 'isTTY');
  });
  const { directory } = project(context, {});
  await assert.rejects(runFix(['--patch', path.join(directory, 'missing')]), /redirect stdout to a file or pipe/);
});

test('patch export is read-only and reproduces scoped fixes byte-for-byte', (context) => {
  const files = {
    'page one.html': '<form>\r\n  <button onclick="save()">Save</button>\r\n</form>\r\n',
    'page two.html': '<form>\n  <button onclick="save()">Save</button>\n</form>',
  };
  const preview = project(context, files);
  const applied = project(context, files);
  const args = ['fix', '--only', 'a11y', '--rule', 'a11y-button-missing-type', '--all', '--no-comments', '--no-format'];
  const patch = preview.run(...args, '--patch');
  assert.equal(patch.status, 0, patch.stderr);
  assert.match(patch.stdout, /^diff --git /);
  assert.match(patch.stdout, /page one\.html/);
  assert.match(patch.stdout, /No newline at end of file/);
  assert.equal(patch.stdout.includes('\u001b'), false);
  assert.doesNotMatch(patch.stdout, /Previewing|Review marked/);
  for (const [file, text] of Object.entries(files)) assert.equal(preview.read(file), text);
  const manual = preview.run('fix', '--only', 'a11y', '--no-comments', '--patch');
  assert.equal(manual.status, 0, manual.stderr);
  assert.equal(manual.stdout, '');
  const review = preview.run('fix', '--only', 'a11y', '--json');
  assert.equal(review.status, 0, review.stderr);
  const [selected] = JSON.parse(review.stdout).pendingReview;
  const exact = preview.run('fix', '--only', 'a11y', '--id', selected.id, '--patch');
  assert.equal(exact.status, 0, exact.stderr);
  assert.equal(Array.from(exact.stdout.matchAll(/^diff --git /gm)).length, 1);
  const git = (...gitArgs: string[]) =>
    spawnSync('git', ['-c', 'core.autocrlf=false', 'apply', ...gitArgs], {
      cwd: preview.directory,
      input: patch.stdout,
      encoding: 'utf8',
    });
  const checked = git('--check');
  assert.equal(checked.status, 0, checked.stderr);
  assert.equal(git().status, 0);
  assert.equal(applied.run(...args).status, 0);
  for (const file of Object.keys(files)) assert.equal(preview.read(file), applied.read(file));
  for (const reason of ['--apply', '--yes', '--json', '--handoff', '--review']) {
    const refused = preview.run('fix', '--patch', reason);
    assert.equal(refused.status, 2);
    assert.equal(refused.stdout, '');
  }
});

test('patch export matches a no-format apply when project formatting would change TypeScript bytes', (context) => {
  const prettier = path.dirname(fileURLToPath(import.meta.resolve('prettier/package.json')));
  const source = [
    'export function labels(names: string[]) {',
    '  return names.reduce<string[]>((labels, name) => [...labels, name], []);',
    '}',
    '',
  ].join('\n');
  const files = {
    'tsconfig.json': '{"files":["site.ts"]}',
    '.prettierrc': '{"semi":false}',
    'node_modules/prettier/package.json': '{"name":"prettier","main":"index.cjs"}',
    'node_modules/prettier/index.cjs': `module.exports = require(${JSON.stringify(prettier)});`,
    'site.ts': source,
  };
  const preview = project(context, files);
  const unformatted = project(context, files);
  const formatted = project(context, files);
  const args = ['fix', '--only', 'perf', '--rule', 'reduce-copy-accumulator', '--no-comments'];
  const patch = preview.run(...args, '--patch');
  assert.equal(patch.status, 0, patch.stderr);
  assert.match(patch.stdout, /^diff --git /);
  assert.equal(preview.read('site.ts'), source);
  const applied = spawnSync('git', ['-c', 'core.autocrlf=false', 'apply'], {
    cwd: preview.directory,
    input: patch.stdout,
    encoding: 'utf8',
  });
  assert.equal(applied.status, 0, applied.stderr);
  const unformattedFix = unformatted.run(...args, '--apply', '--no-format');
  assert.equal(unformattedFix.status, 0, unformattedFix.stderr);
  const formattedFix = formatted.run(...args, '--apply');
  assert.equal(formattedFix.status, 0, formattedFix.stderr);
  assert.equal(preview.read('site.ts'), unformatted.read('site.ts'));
  assert.notEqual(preview.read('site.ts'), formatted.read('site.ts'));
});

test('patch export and dry runs refuse a change invalidating another selected proof', (context) => {
  const source = example + "\nexport function fail() { throw 'failure'; }\n";
  const { run, read } = project(context, {
    'package.json': '{}',
    'tsconfig.json': '{"files":["site.ts"],"compilerOptions":{"types":[],"target":"es2022"}}',
    'site.ts': source,
  });
  const args = ['fix', '--only', 'perf,rel', '--all', '--no-format', '--no-comments', '--no-verify-types'];
  for (const mode of [['--patch'], ['--dry-run', '--json'], ['--json']]) {
    const result = run(...args, ...mode);
    assert.equal(result.status, 2, result.stdout + result.stderr);
    assert.equal(result.stdout, '');
    assert.match(result.stderr, /another selected edit changes its project sources/);
    assert.doesNotMatch(result.stderr, /Unexpected Loadwise error|crash report/i);
    assert.equal(read('site.ts'), source);
  }
});

test('upload limits need explicit selection or individual interactive approval', (context) => {
  const source =
    "import { FileInterceptor } from '@nestjs/platform-express';\nexport const upload = FileInterceptor('file');\n";
  const { run, read, directory } = project(context, {
    'package.json': '{"type":"module","dependencies":{"@nestjs/platform-express":"1.0.0"}}',
    'tsconfig.json': '{"files":["upload.ts"],"compilerOptions":{"module":"NodeNext","target":"ES2022","types":[]}}',
    'node_modules/@nestjs/platform-express/package.json': '{"name":"@nestjs/platform-express","types":"index.d.ts"}',
    'node_modules/@nestjs/platform-express/index.d.ts':
      'export declare function FileInterceptor(field: string, options?: unknown): unknown;',
    'upload.ts': source,
    '.loadwise-fixture/tty.cjs': "Object.defineProperty(process.stdin, 'isTTY', { value: true });",
  });
  const args = ['fix', '--only', 'rel', '--rule', 'upload-without-size-limit', '--no-format', '--no-comments'];
  let id = '';
  for (const mode of [[], ['--apply'], ['--all']]) {
    const result = run(...args, ...mode, '--json');
    assert.equal(result.status, 0, result.stderr);
    const report = JSON.parse(result.stdout);
    assert.equal(report.applied.length, 0);
    assert.equal(report.pendingReview.length, 1, result.stdout + result.stderr);
    assert.equal(report.pendingReview[0].fix.requiresExplicitSelection, true);
    id = report.pendingReview[0].id;
    assert.equal(read('upload.ts'), source);
  }
  const interactive = (input: string, flags = [...args, '--interactive']) =>
    spawnSync(process.execPath, ['--require', './.loadwise-fixture/tty.cjs', bin, ...flags], {
      cwd: directory,
      input,
      encoding: 'utf8',
      env: { ...process.env, LOADWISE_AGENT: '0' },
    });
  for (const flags of [
    [...args, '--interactive'],
    ['rel', '--fix', '--no-format', '--no-comments'],
  ]) {
    const declined = interactive('a\nn\n', flags);
    assert.equal(declined.status, 0, declined.stderr);
    assert.match(declined.stdout, /Apply this review-marked fix/);
    assert.equal(read('upload.ts'), source);
  }
  const accepted = interactive('y\n');
  assert.equal(accepted.status, 0, accepted.stderr);
  const expected = read('upload.ts');
  assert.match(expected, /MAX_UPLOAD_FILE_SIZE_BYTES/);
  fs.writeFileSync(path.join(directory, 'upload.ts'), source);
  const selected = run(...args, '--id', id, '--json');
  assert.equal(selected.status, 0, selected.stderr);
  assert.equal(read('upload.ts'), expected);
});

test('a patch can create a nested file with exact line endings and no final newline', (context) => {
  const directory = tempDirectory(context, 'loadwise-new-patch-');
  const file = path.join(directory, 'nested folder', 'generated.txt');
  const after = 'one\r\ntwo';
  const patch = renderFixPatch([{ file, before: undefined, after }], directory);
  assert.match(patch.toString('utf8'), /new file mode/);
  assert.equal(fs.existsSync(file), false);
  for (const args of [['--check'], []]) {
    const result = spawnSync('git', ['-c', 'core.autocrlf=false', 'apply', ...args], {
      cwd: directory,
      input: patch,
      encoding: 'utf8',
    });
    assert.equal(result.status, 0, result.stderr);
  }
  assert.deepEqual(fs.readFileSync(file), Buffer.from(after));
});

test('patch context and new-file bytes ignore Git display and global attributes settings', (context) => {
  const directory = tempDirectory(context, 'loadwise-patch-git-config-');
  const config = path.join(directory, '.gitconfig');
  const attributes = path.join(directory, 'attributes');
  fs.writeFileSync(attributes, '*.txt text eol=lf\n');
  execFileSync('git', ['config', '--file', config, 'diff.context', '0']);
  execFileSync('git', ['config', '--file', config, 'core.attributesFile', attributes]);
  const previousConfig = process.env.GIT_CONFIG_GLOBAL;
  const previousDiffOpts = process.env.GIT_DIFF_OPTS;
  context.after(() => {
    if (previousConfig === undefined) delete process.env.GIT_CONFIG_GLOBAL;
    else process.env.GIT_CONFIG_GLOBAL = previousConfig;
    if (previousDiffOpts === undefined) delete process.env.GIT_DIFF_OPTS;
    else process.env.GIT_DIFF_OPTS = previousDiffOpts;
  });
  process.env.GIT_CONFIG_GLOBAL = config;
  process.env.GIT_DIFF_OPTS = '--unified=0';
  const existing = path.join(directory, 'existing.txt');
  const generated = path.join(directory, 'generated.txt');
  const before = 'first\nsecond\nthird\n';
  const after = 'first\nchanged\nthird\n';
  const created = 'one\r\ntwo';
  fs.writeFileSync(existing, before);
  const patch = renderFixPatch(
    [
      { file: existing, before, after },
      { file: generated, before: undefined, after: created },
    ],
    directory,
  );
  for (const args of [['--check'], []]) {
    const applied = spawnSync('git', ['apply', ...args], { cwd: directory, input: patch, encoding: 'utf8' });
    assert.equal(applied.status, 0, applied.stderr);
  }
  assert.deepEqual(fs.readFileSync(existing), Buffer.from(after));
  assert.deepEqual(fs.readFileSync(generated), Buffer.from(created));
});

test('patch export ignores attributes from an inherited Git repository', (context) => {
  const repository = tempDirectory(context, 'loadwise-patch-inherited-git-');
  const directory = tempDirectory(context, 'loadwise-patch-selected-project-');
  const ordinaryEnv = Object.fromEntries(
    Object.entries(process.env).filter(([name]) => !name.toUpperCase().startsWith('GIT_')),
  );
  execFileSync('git', ['init', '--quiet'], { cwd: repository, env: ordinaryEnv });
  const gitDir = path.join(repository, '.git');
  fs.mkdirSync(path.join(gitDir, 'info'), { recursive: true });
  fs.writeFileSync(path.join(gitDir, 'info', 'attributes'), '*.txt text eol=lf\n');
  const inherited = { GIT_DIR: gitDir, GIT_WORK_TREE: repository, GIT_COMMON_DIR: gitDir };
  for (const [name, value] of Object.entries(inherited)) {
    const previous = process.env[name];
    context.after(() => {
      if (previous === undefined) delete process.env[name];
      else process.env[name] = previous;
    });
    process.env[name] = value;
  }
  const generated = path.join(directory, 'generated.txt');
  const text = 'one\r\ntwo';
  const patch = renderFixPatch([{ file: generated, before: undefined, after: text }], directory);
  const applied = spawnSync('git', ['-c', 'core.autocrlf=false', 'apply'], {
    cwd: directory,
    env: ordinaryEnv,
    input: patch,
    encoding: 'utf8',
  });
  assert.equal(applied.status, 0, applied.stderr);
  assert.deepEqual(fs.readFileSync(generated), Buffer.from(text));
});

test('a recorded apply prints an undo command for the selected project', (context) => {
  const nested = 'nested project';
  const file = nested + '/page.html';
  const original = '<form><button onclick="save()">Save</button></form>';
  const { directory, run, read } = project(context, { [nested + '/package.json']: '{}', [file]: original });
  const result = run('fix', nested, '--all', '--only', 'a11y', '--no-comments', '--no-format', '--record-reversal');
  assert.equal(result.status, 0, result.stderr);
  assert.notEqual(read(file), original);
  const hint = result.stdout.match(/^loadwise fix --reverse ([\da-f-]+) (.+)$/m);
  assert.ok(hint, result.stdout);
  const target = path.join(directory, nested);
  assert.equal(hint[2].trimEnd(), quoteArgument(target));
  const preview = run('fix', '--reverse', hint[1], target, '--json');
  assert.equal(preview.status, 0, preview.stderr);
  assert.equal(JSON.parse(preview.stdout).dryRun, true);
});

test('bare fix previews automatic edits and --apply writes them while listing individual review sites', (context) => {
  const validation =
    "import { ValidationPipe } from '@nestjs/common';\ndeclare const app: any;\napp.useGlobalPipes(new ValidationPipe());\n";
  const { run, read } = project(context, {
    'package.json': '{}',
    'tsconfig.json': '{"files":["slow.ts","validation.ts"]}',
    'slow.ts': example,
    'validation.ts': validation,
    'node_modules/@nestjs/common/index.d.ts': 'export declare class ValidationPipe { constructor(options?: object); }',
  });
  const preview = run('fix');
  assert.equal(preview.status, 0, preview.stdout + preview.stderr);
  assert.match(preview.stdout, /^Previewing fixes\nScope: \. \(all files\)\nCheckers: perf, rel, maint, sec, a11y\n/);
  assert.match(preview.stdout, /^npx loadwise fix --apply$/m);
  assert.equal(read('slow.ts'), example);
  const fixed = run('fix', '--apply');
  assert.equal(fixed.status, 0, fixed.stdout + fixed.stderr);
  assert.match(fixed.stdout, /^Applying fixes\nScope: \. \(all files\)\n/);
  assert.match(
    fixed.stdout,
    /Requires individual review \(1\)\n  validation\.ts:\d+  sec\/nest-validation-without-whitelist  #[0-9a-f]+/,
  );
  assert.match(fixed.stdout, /3 automatic fixes in 1 file/);
  assert.equal(read('validation.ts'), validation);
  assert.notEqual(read('slow.ts'), example);
  assert.equal(run('perf', '-p', '.', '--json').status, 0);
  const reviewed = run('fix', '--all', 'security', '--json');
  assert.equal(reviewed.status, 0, reviewed.stderr);
  const report = JSON.parse(reviewed.stdout);
  assert.ok(
    report.applied.some(
      (finding: FixableFinding) => finding.fix.requiresReview && finding.ruleId === 'nest-validation-without-whitelist',
    ),
  );
  assert.deepEqual(report.pendingReview, []);
});

test('email autocomplete requires an individually selected finding', (context) => {
  const source = '<form><input type="email" id="email" name="email" aria-label="Email"></form>\n';
  const { run, read } = project(context, { 'profile.html': source });
  const rule = 'a11y-input-missing-autocomplete';
  const options = ['fix', '--only', 'a11y', '--rule', rule, '--no-comments', '--no-format', '--json'];
  const reportFor = (...args: string[]) => {
    const result = run(...options, ...args);
    assert.equal(result.status, 0, result.stdout + result.stderr);
    return JSON.parse(result.stdout);
  };

  const bulk = reportFor('--all');
  assert.deepEqual(bulk.applied, []);
  assert.equal(read('profile.html'), source);
  const [pending] = bulk.pendingReview;
  assert.equal(bulk.pendingReview.length, 1);
  assert.equal(pending.ruleId, rule);
  assert.equal(pending.fix.requiresExplicitSelection, true);
  assert.match(pending.fix.note, /own email address/);

  const preview = reportFor('--dry-run', '--id', pending.id);
  assert.equal(preview.applied[0].id, pending.id);
  assert.equal(read('profile.html'), source);
  const selected = reportFor('--id', pending.id);
  assert.equal(selected.applied[0].id, pending.id);
  assert.deepEqual(selected.pendingReview, []);
  assert.equal(read('profile.html'), source.replace('<input', '<input autocomplete="email"'));
});

test('numeric sort suggestions require review before the reduction can be selected', (context) => {
  const source = 'export function minimum(scores: number[]) { return [...scores].sort((a, b) => a - b)[0]; }';
  const { run, read } = project(context, {
    'tsconfig.json': '{"compilerOptions":{"strict":true,"target":"ES2022"},"files":["scores.ts"]}',
    'scores.ts': source,
  });
  const rule = 'numeric-sort-for-extreme';
  const options = ['fix', '--only', 'perf', '--rule', rule, '--json'];
  const reportFor = (...args: string[]) => {
    const result = run(...options, ...args);
    assert.equal(result.status, 0, result.stdout + result.stderr);
    assert.equal(read('scores.ts'), source);
    return JSON.parse(result.stdout);
  };
  const preview = reportFor();
  assert.deepEqual(preview.applied, []);
  assert.equal(preview.pendingReview.length, 1);
  const [finding] = preview.pendingReview;
  assert.equal(finding.ruleId, rule);
  assert.equal(finding.fix.requiresReview, true);
  assert.match(finding.fix.note, /holes.*NaN/);

  const applied = reportFor('--apply');
  assert.deepEqual(applied.applied, []);
  assert.deepEqual(applied.pendingReview, preview.pendingReview);

  const selected = reportFor('--id', finding.id, '--dry-run');
  assert.equal(selected.dryRun, true);
  assert.equal(selected.applied.length, 1);
  assert.equal(selected.applied[0].id, finding.id);
  assert.match(selected.applied[0].fix.changes[0].after, /scores\.reduce/);
});

test('interactive unified fixes require a terminal and keep review approval separate from accept-all', (context) => {
  const review = 'export function minimum(scores: number[]) { return [...scores].sort((a, b) => a - b)[0]; }';
  const profile = '<form><input type="email" id="email" name="email" aria-label="Email"></form>\n';
  const editedMeanwhile = 'export const changedDuringPrompt = true;';
  const { directory, read, run } = project(context, {
    'tsconfig.json': '{"compilerOptions":{"target":"ES2022","strict":true},"files":["slow.ts","reviews.ts"]}',
    'slow.ts': example,
    'reviews.ts': review,
    'profile.html': profile,
    '.loadwise-fixture/fixture-tty.cjs': `
Object.defineProperty(process.stdin, 'isTTY', { value: true });
if (process.env.LOADWISE_TEST_EDIT_DURING_PROMPT === '1') {
  const write = process.stdout.write.bind(process.stdout);
  process.stdout.write = (chunk, ...options) => {
    if (String(chunk).startsWith('Apply this fix?')) {
      require('node:fs').writeFileSync('slow.ts', ${JSON.stringify(editedMeanwhile)});
    }
    return write(chunk, ...options);
  };
}
`,
  });
  const args = ['fix', '--only', 'perf', '--interactive', '--no-format'];
  const redirected = run(...args);
  assert.equal(redirected.status, 2, redirected.stdout + redirected.stderr);
  assert.match(redirected.stderr, /interactive.*terminal/i);
  const terminal = (input: string, editDuringPrompt = false, modeArgs = args) =>
    spawnSync(
      process.execPath,
      ['--require', path.join(directory, '.loadwise-fixture', 'fixture-tty.cjs'), bin, ...modeArgs],
      {
        cwd: directory,
        input,
        encoding: 'utf8',
        env: { ...process.env, LOADWISE_AGENT: '0', LOADWISE_TEST_EDIT_DURING_PROMPT: editDuringPrompt ? '1' : '0' },
      },
    );
  const incompatible = run(...args, '--reverse', 'example');
  assert.equal(incompatible.status, 2, incompatible.stderr);
  assert.match(incompatible.stderr, /interactive cannot be combined with --reverse/);
  const eof = terminal('');
  assert.equal(eof.status, 0, eof.stderr);
  assert.equal(read('slow.ts'), example);
  const refused = terminal('y\nq\n', true);
  assert.equal(refused.status, 2, refused.stderr);
  assert.match(refused.stderr, /changed since the scan.*No fixes applied/);
  assert.equal(read('slow.ts'), editedMeanwhile);
  fs.writeFileSync(path.join(directory, 'slow.ts'), example);

  const accepted = terminal('a\na\nq\n');
  assert.equal(accepted.status, 0, accepted.stderr);
  assert.match(accepted.stdout, /slow\.ts.*array-repeated-membership/);
  assert.match(accepted.stdout, /reviews\.ts.*numeric-sort-for-extreme/);
  assert.match(accepted.stdout, /Apply this review-marked fix/);
  assert.notEqual(read('slow.ts'), example);
  assert.equal(read('reviews.ts'), review);

  const emailMode = [
    'fix',
    '--only',
    'a11y',
    '--rule',
    'a11y-input-missing-autocomplete',
    '--interactive',
    '--no-format',
  ];
  const emailDeclined = terminal('a\nn\n', false, emailMode);
  assert.equal(emailDeclined.status, 0, emailDeclined.stderr);
  assert.match(emailDeclined.stdout, /Apply this review-marked fix/);
  assert.equal(read('profile.html'), profile);
  const emailApproved = terminal('y\n', false, emailMode);
  assert.equal(emailApproved.status, 0, emailApproved.stderr);
  assert.match(read('profile.html'), /autocomplete="email"/);
});

test('a skipped or failed checker stops the batch before any source edit', (context) => {
  const brokenConfigs: { files: FileMap; reason: RegExp }[] = [
    {
      files: {
        'tsconfig.json': '{"files":["slow.ts"]}',
        'loadwise.config.json': JSON.stringify({ maintainability: { exclude: 'generated' } }),
      },
      reason: /did not complete/,
    },
    { files: {}, reason: /No tsconfig.json or jsconfig.json in .*No fixes applied/ },
  ];
  for (const { files, reason } of brokenConfigs) {
    const { run, read } = project(context, { ...files, 'slow.ts': example });
    const fixed = run('fix', '--yes');
    assert.equal(fixed.status, 2, fixed.stdout + fixed.stderr);
    assert.match(fixed.stderr, reason);
    assert.equal(read('slow.ts'), example);
  }
});

test('bulk JSON keeps evidence of applied edits alongside findings left for the agent', (context) => {
  const connection = 'export const config = { ssl: { rejectUnauthorized: false as const } };';
  const { run, read } = project(context, {
    'tsconfig.json': '{"files":["slow.ts","connection.ts"]}',
    'slow.ts': example,
    'connection.ts': connection,
  });
  const preview = run('fix', '--dry-run', '--only', 'perf,sec', '--json');
  assert.equal(preview.status, 0, preview.stderr);
  const { manual, applied } = JSON.parse(preview.stdout);
  const requested = [manual[0].id, applied[0].id].join(',');
  const mixed = run('fix', '--only', 'perf,sec', '--id', requested);
  assert.equal(mixed.status, 2);
  assert.match(mixed.stderr, /has no generated fix/);
  assert.equal(read('slow.ts'), example);
  const fixed = run('fix', '--yes', 'performance', 'security', '--json');
  assert.equal(fixed.status, 0, fixed.stderr);
  const report = JSON.parse(fixed.stdout);
  assert.equal(report.changedFiles, 1);
  assert.equal(report.applied.length, 3);
  for (const finding of report.applied) {
    assert.equal(finding.checker, 'perf');
    assert.ok(finding.id && finding.ruleId && finding.message);
    for (const { file, before, after } of finding.fix.changes) {
      assert.ok(example.includes(before));
      assert.ok(read(file).includes(after));
    }
  }
  assert.ok(report.manual.some((finding: Finding) => finding.ruleId === 'tls-verification-disabled'));
  assert.deepEqual(report.pendingReview, []);
  assert.match(report.instructions, /Review the changes and remaining findings/);
  const second = run('fix', '--yes', 'performance', '--json');
  assert.equal(second.status, 0, second.stderr);
  const clean = JSON.parse(second.stdout);
  assert.equal(clean.changedFiles, 0);
  assert.deepEqual(clean.applied, []);
  assert.deepEqual(clean.manual, []);
  assert.match(clean.instructions, /No findings in the selected checkers/);
});

test('bulk preflight coalesces identical edits, rejects stale ones and defers overlapping ones', (context) => {
  const original = 'one\r\ntwo\r\nthree\r\n';
  const { directory, read } = project(context, { 'source.txt': original, 'other.txt': 'other\n' });
  const replaceOne = finding('source.txt', 1, 'one', 'first');
  const unrelated = finding('other.txt', 1, 'other', 'updated');
  const overlap = finding('source.txt', 1, 'one\ntwo', 'pair');
  const stale = finding('source.txt', 2, 'one', 'first');
  assert.throws(() => applyBulkFixes([unrelated, replaceOne, stale], directory), /changed since/);
  assert.equal(read('source.txt'), original);
  assert.equal(read('other.txt'), 'other\n');
  const deferred = applyBulkFixes([unrelated, replaceOne, overlap], directory);
  assert.deepEqual(
    deferred.refused.map(({ finding: refusedFinding }) => refusedFinding),
    [overlap],
  );
  assert.equal(read('source.txt'), original.replace('one', 'first'));
  assert.equal(read('other.txt'), 'updated\n');
  fs.writeFileSync(path.join(directory, 'source.txt'), original);
  assert.equal(applyBulkFixes([replaceOne, replaceOne], directory).changedFiles, 1);
  assert.equal(read('source.txt'), original.replace('one', 'first'));
});

test('a review-only hunk reserves its original lines against automatic fixes from every checker', (context) => {
  const { directory, read } = project(context, { 'source.txt': 'one\ntwo\nthree\nfour\n', 'other.txt': 'other' });
  const gated = finding('source.txt', 2, 'two\nthree', 'reviewed change');
  gated.fix.requiresReview = true;
  const identical = finding('./source.txt', 2, 'two\nthree', 'reviewed change');
  const partial = finding(path.join(directory, 'source.txt'), 1, 'one\ntwo', 'different change');
  partial.fix.changes.push(...finding('other.txt', 1, 'other', 'part of the same fix').fix.changes);
  const adjacent = finding('source.txt', 4, 'four', 'automatic change');
  const filtered = applyBulkFixes([identical], directory, { reviewReservations: [identical, gated] });
  assert.deepEqual(filtered.review, [identical]);
  assert.equal(read('source.txt'), 'one\ntwo\nthree\nfour\n');
  const result = applyBulkFixes([identical, partial, adjacent, gated], directory);
  assert.deepEqual(result.review, [identical, partial, gated]);
  assert.deepEqual(result.automatic, [adjacent]);
  assert.equal(read('source.txt'), 'one\ntwo\nthree\nautomatic change\n');
  assert.equal(read('other.txt'), 'other');
});

test('disjoint edits may not add duplicate bindings or helper implementations to the same scope', (context) => {
  const original = 'export function example() {\n  first();\n  second();\n}\n';
  const { directory, read } = project(context, { 'sample.ts': original });
  for (const helper of ['const lookup = new Map();', 'function lookup() {}']) {
    const edits = ['first', 'second'].map((call, index) =>
      finding('sample.ts', index + 2, `  ${call}();`, `  ${helper}\n  ${call}();`),
    );
    const result = applyBulkFixes(edits, directory);
    assert.equal(result.applied.length, 0);
    assert.equal(result.refused.length, edits.length);
    assert.ok(result.refused.every(({ reason }) => /redeclare|duplicate implementation/.test(reason)));
    assert.equal(read('sample.ts'), original);
  }
});

test('a combined fix cannot change a target outside the current project', (context) => {
  const outside = project(context, { 'sibling.txt': 'original' });
  const inside = project(context, { 'source.txt': 'source' });
  const sibling = path.relative(inside.directory, path.join(outside.directory, 'sibling.txt'));
  const edits = [finding('source.txt', 1, 'source', 'edited'), finding(sibling, 1, 'original', 'edited')];
  assert.throws(() => applyBulkFixes(edits, inside.directory), /outside the current project/);
  assert.equal(inside.read('source.txt'), 'source');
  assert.equal(outside.read('sibling.txt'), 'original');
});

test('a failed file replacement preserves previous file contents and cleans up staged copies', (context) => {
  const { directory, read } = project(context, { 'first.txt': 'one', 'second.txt': 'two' });
  const rename = fs.renameSync;
  context.mock.method(fs, 'renameSync', (from: string, to: string) => {
    if (path.basename(to) === 'second.txt') throw new Error('replacement failed');
    return rename(from, to);
  });
  const edits = [finding('first.txt', 1, 'one', 'first'), finding('second.txt', 1, 'two', 'second')];
  assert.throws(() => applyBulkFixes(edits, directory), /replacement failed/);
  assert.equal(read('first.txt'), 'one');
  assert.equal(read('second.txt'), 'two');
  assert.deepEqual(fs.readdirSync(directory).sort(), ['first.txt', 'loadwise.config.json', 'second.txt']);
});

test('transient EPERM errors during file replacement are retried before succeeding', (context) => {
  const { directory, read } = project(context, { 'file.txt': 'before' });
  const rename = fs.renameSync;
  let attempts = 0;
  context.mock.method(fs, 'renameSync', (from: string, to: string) => {
    attempts++;
    if (attempts <= 2) {
      const error = Object.assign(new Error('operation not permitted'), { code: 'EPERM' });
      throw error;
    }
    return rename(from, to);
  });
  applyBulkFixes([finding('file.txt', 1, 'before', 'after')], directory);
  assert.equal(attempts, 3);
  assert.equal(read('file.txt'), 'after');
});

test('fix preview, apply and a checker-specific fix refuse lossy UTF-8 without writing source', (context) => {
  const source =
    'export const label = "PLACEHOLDER";\nexport function hasRows(rows: number[]) {\n  return rows.filter(row => row > 0).length > 0;\n}\n';
  const { directory, run, read } = project(context, {
    'tsconfig.json': '{"compilerOptions":{"target":"ES2022"},"include":["*.ts"]}',
    'safe.ts': source,
    'legacy.ts': source,
  });
  const legacy = path.join(directory, 'legacy.ts');
  const [head, tail] = source.split('PLACEHOLDER');
  const bytes = Buffer.concat([Buffer.from(head), Buffer.from([0xe9]), Buffer.from(tail)]);
  fs.writeFileSync(
    legacy,
    Buffer.concat([
      Buffer.from(head),
      Buffer.from([0xe9]),
      Buffer.from(tail.replace('rows.filter(row => row > 0).length > 0', 'rows.some(row => row > 0)')),
    ]),
  );
  execFileSync('git', ['init', '-q'], { cwd: directory });
  execFileSync('git', ['add', '.'], { cwd: directory });
  execFileSync(
    'git',
    [
      '-c',
      'user.name=Fixture',
      '-c',
      'user.email=fixture@example.invalid',
      '-c',
      'commit.gpgsign=false',
      'commit',
      '-qm',
      'fixture',
    ],
    { cwd: directory },
  );
  fs.writeFileSync(legacy, bytes);
  const scan = run('perf', '-p', '.', '--json');
  const findings = JSON.parse(scan.stdout).findings.filter(
    (finding: Finding) => finding.ruleId === 'filter-for-existence',
  );
  assert.equal(findings.length, 2);
  const ids = findings.map((finding: Finding) => finding.id).join(',');
  for (const mode of [[], ['--apply', '--uncommitted'], ['--apply'], ['--id', ids]]) {
    const result = run('fix', '--only', 'perf', '--rule', 'filter-for-existence', '--json', ...mode);
    assert.notEqual(result.status, 0);
    assert.match(result.stderr, /Invalid UTF-8.*legacy\.ts/);
    assert.deepEqual(fs.readFileSync(legacy), bytes);
    assert.equal(read('safe.ts'), source);
  }
  const legacyId = findings.find((finding: Finding) => finding.file?.endsWith('legacy.ts')).id;
  const selected = run('perf', '-p', '.', '--fix', '--only', legacyId, '--json');
  assert.equal(selected.status, 2);
  assert.match(JSON.parse(selected.stdout).failed[0].reason, /Invalid UTF-8.*legacy\.ts/);
  assert.deepEqual(fs.readFileSync(legacy), bytes);

  const valid = '\uFEFF' + source.replace('PLACEHOLDER', 'cafÃ© \uFFFD');
  fs.writeFileSync(legacy, valid);
  const accepted = run(
    'fix',
    '--apply',
    '--only',
    'perf',
    '--rule',
    'filter-for-existence',
    '--no-comments',
    '--no-format',
    '--json',
  );
  assert.equal(accepted.status, 0, accepted.stderr);
  assert.deepEqual(
    fs.readFileSync(legacy),
    Buffer.from(valid.replace('rows.filter(row => row > 0).length > 0', 'rows.some(row => row > 0)')),
  );
});
