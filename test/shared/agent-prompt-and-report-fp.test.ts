import assert from 'node:assert/strict';
import childProcess, { spawnSync } from 'node:child_process';
import { EventEmitter } from 'node:events';
import { syncBuiltinESMExports } from 'node:module';
import path from 'node:path';
import { test } from 'node:test';
import { isAgentSession } from '../../lib/shared/agent/agent-session.js';
import { buildFpIssueUrl, runReportFp, sanitizeFpText } from '../../lib/shared/report-fp.js';
import { packageRoot } from '../../lib/shared/package-root.js';
import { assertLinearTime } from './linear-time.js';

const binEntry = path.join(packageRoot, 'dist/bin/loadwise.js');

test('loadwise agent prompt builds default and PR-scoped prompts with high-signal rules', () => {
  const baseRun = spawnSync(process.execPath, [binEntry, 'agent', 'prompt'], { encoding: 'utf8' });
  assert.equal(baseRun.status, 0);
  const base = baseRun.stdout;
  assert.ok(base.includes('npx loadwise check --only perf,rel --json'));
  assert.match(base, /--min-impact high.*triage/i);
  assert.ok(base.includes('npx loadwise agent history perf,rel'));
  assert.match(base, /even if the current scan has no findings/);
  assert.match(base, /agent verify --outcomes outcomes.json before.json triage.json history.json after.json/);
  assert.match(base, /--save/);
  assert.ok(base.includes('pg-transaction-on-pool'));
  assert.ok(base.includes('array-repeated-find'));
  assert.ok(base.includes('if you do not have shell access'));
  assert.ok(base.includes('For check-only requests, report recommended fixes vs. false positives'));
  assert.ok(!base.includes('report-fp'));
  assert.ok(base.includes('npx loadwise fix --only perf,rel --id FINDING_ID --dry-run'));
  assert.match(base, /approval for the selected finding/);
  assert.match(base, /rescans the project and can format the edits/);
  assert.match(base, /Compare the actual diff with the preview/);
  assert.ok(base.includes('requiresExplicitSelection'));

  const prRun = spawnSync(
    process.execPath,
    [binEntry, 'agent', 'prompt', '--pr', '--checkers', 'perf,rel,sec', '--report-fp'],
    { encoding: 'utf8' },
  );
  assert.equal(prRun.status, 0);
  assert.ok(prRun.stdout.includes('npx loadwise check --only perf,rel,sec --changed-since origin/main --json'));
  assert.ok(prRun.stdout.includes('npx loadwise report-fp --rule'));
  assert.ok(prRun.stdout.includes('npx loadwise agent history perf,rel,sec'));
  assert.ok(
    prRun.stdout.includes(
      'npx loadwise agent triage --only perf,rel,sec --changed-since origin/main --include-review-first --json',
    ),
  );
  assert.ok(
    prRun.stdout.includes('npx loadwise fix --only perf,rel,sec --changed-since origin/main --id FINDING_ID --dry-run'),
  );
  assert.doesNotMatch(prRun.stdout, /--fix --only/);
  const reflog = spawnSync(process.execPath, [binEntry, 'agent', 'prompt', '--changed-since', 'HEAD@{1}'], {
    encoding: 'utf8',
  });
  assert.equal(reflog.status, 0);
  assert.equal(reflog.stdout.split("--changed-since 'HEAD@{1}'").length - 1, 3);
});

test('sanitizeFpText strips Windows/POSIX paths, tokens, credentialed URLs, and emails', () => {
  const raw =
    'Ran on C:\\Users\\alice\\secret-repo\\src\\db.ts and /home/alice/app/index.ts with postgres://user:pass@db.internal/prod Bearer secret123 ghp_1234567890abcdef alice@company.com';
  const cleaned = sanitizeFpText(raw);
  assert.ok(!cleaned.includes('alice'));
  assert.ok(!cleaned.includes('secret-repo'));
  assert.ok(!cleaned.includes('pass@db.internal'));
  assert.ok(!cleaned.includes('secret123'));
  assert.ok(!cleaned.includes('ghp_1234567890abcdef'));
  assert.ok(cleaned.includes('<redacted-path>'));
  assert.ok(cleaned.includes('<redacted-url>'));
  assert.ok(cleaned.includes('<redacted-token>'));
  assert.ok(cleaned.includes('<redacted-email>'));
});

test('buildFpIssueUrl validates rule id and populates false-positive template params safely', () => {
  assert.throws(() => buildFpIssueUrl({ rule: 'not-a-real-rule-id' }), /Unknown rule/);

  const rawUrl = buildFpIssueUrl({
    rule: 'array-repeated-find',
    command: 'npx loadwise check C:\\Users\\dev\\private-app --only perf',
    note: 'Lookup runs on 3 fixed items inside /home/dev/private-app/config.ts',
  });
  const parsed = new URL(rawUrl);
  assert.equal(parsed.origin + parsed.pathname, 'https://github.com/loadwise-dev/loadwise/issues/new');
  assert.equal(parsed.searchParams.get('template'), 'false-positive.yml');
  assert.equal(parsed.searchParams.get('rule'), 'array-repeated-find');
  assert.ok(!parsed.searchParams.get('command')?.includes('private-app'));
  assert.ok(!parsed.searchParams.get('why')?.includes('private-app'));
  assert.ok(parsed.searchParams.get('code')?.includes('Replace with a minimal'));
  assert.ok(parsed.searchParams.get('version')?.includes('Node'));

  const quotedUrl = buildFpIssueUrl({
    rule: 'array-repeated-find',
    command: 'npx loadwise check "C:\\Users\\Alice Smith\\My Secret Repo\\src\\db query.ts" --only perf',
    expected: 'No warning for "/Users/Alice Smith/My Secret Repo/src/db query.ts"',
    note: 'Looked at "C:\\Users\\Alice Smith\\My Secret Repo\\src\\db query.ts" and \'/opt/My Secret Repo/sub dir/file.ts\'',
  });
  const decoded = new URL(quotedUrl).searchParams;
  for (const field of ['title', 'command', 'expected', 'why']) {
    const value = decoded.get(field) ?? '';
    assert.ok(!value.includes('Alice Smith'), field);
    assert.ok(!value.includes('My Secret Repo'), field);
    assert.ok(!value.includes('db query.ts'), field);
    assert.ok(!value.includes('file.ts'), field);
  }
  assert.ok(decoded.get('command')?.includes('npx loadwise check "<redacted-path>" --only perf'));
});

test('sanitizeFpText redacts quoted paths before Bearer, keeps text after the closing quote, and handles root-level files', () => {
  assert.ok(!sanitizeFpText('"/Users/Alice Smith/Bearer Project/file.ts"').includes('Smith'));
  assert.equal(
    sanitizeFpText('Run "/tmp/a b/file" and then "/x/y"'),
    'Run "<redacted-path>" and then "<redacted-path>"',
  );
  assert.ok(!sanitizeFpText('"/Private Project.txt"').includes('Private'));
});

test('sanitizeFpText redacts whole quoted paths with escaped quotes or credentialed URLs inside', () => {
  const escaped = sanitizeFpText('"/Users/Alice Smith/secret\\"backup file.ts"');
  assert.ok(!escaped.includes('backup') && !escaped.includes('Smith'));
  const trailingSeparator = sanitizeFpText('Use "C:\\Private Project\\" and keep "this explanation".');
  assert.ok(!trailingSeparator.includes('Private') && trailingSeparator.includes('this explanation'));
  const withUrl = sanitizeFpText('"/Users/Alice Smith/https://u:p@host/file"');
  assert.ok(!withUrl.includes('Smith') && !withUrl.includes('u:p'));
});

test('sanitizeFpText scans long unterminated quoted paths in linear time', () => {
  assertLinearTime((scale) => sanitizeFpText(`"${'/a'.repeat(50_000 * scale)}`));
});

test('report-fp removes credentials in database, queue and custom URL schemes', () => {
  assert.equal(sanitizeFpText('postgres://user:fi?xture@server/database'), '<redacted-url>');
  for (const scheme of ['postgresql', 'mongodb+srv', 'rediss', 'amqp', 'vendor-2.0']) {
    assert.equal(sanitizeFpText(`${scheme}://user:fixture@server/database`), '<redacted-url>');
    assert.equal(sanitizeFpText(`${scheme}://server`), `${scheme}://server`);
  }
});

test('report-fp removes complete quoted environment values, including spaces and escaped quotes', () => {
  const url = buildFpIssueUrl({
    rule: 'array-repeated-find',
    command: 'API_KEY="fixture value" npx loadwise check',
    note: "DB_PASSWORD='fixture value' deliberate",
    expected: 'MY_AUTH="fixture\\" value" still valid',
  });
  const fields = new URL(url).searchParams;
  assert.equal(fields.get('command'), '<redacted-env> npx loadwise check');
  assert.equal(fields.get('expected'), '<redacted-env> still valid');
  assert.equal(fields.get('why'), '<redacted-env> deliberate');
  assert.doesNotMatch(fields.get('title') ?? '', /fixture|value/);
});

test('report-fp uses the absolute Windows browser launcher', { skip: process.platform !== 'win32' }, (context) => {
  const child = Object.assign(new EventEmitter(), { unref() {} });
  const launch = context.mock.method(childProcess, 'spawn', () => child);
  context.mock.method(console, 'log', () => {});
  syncBuiltinESMExports();
  try {
    assert.equal(runReportFp(['--rule', 'array-repeated-find', '--open']), 0);
    const [command, , options] = launch.mock.calls[0].arguments;
    assert.equal(command, path.join(process.env.SystemRoot || 'C:\\Windows', 'System32', 'rundll32.exe'));
    assert.equal(options?.windowsHide, true);
  } finally {
    launch.mock.restore();
    syncBuiltinESMExports();
  }
});

test('CLI smoke: loadwise agent prompt and loadwise report-fp run without network or browser', () => {
  const promptRun = spawnSync(process.execPath, [binEntry, 'agent', 'prompt', '--pr', '--report-fp'], {
    encoding: 'utf8',
  });
  assert.equal(promptRun.status, 0);
  assert.ok(promptRun.stdout.includes('--changed-since origin/main'));

  const fpRun = spawnSync(
    process.execPath,
    [binEntry, 'report-fp', '--rule', 'array-repeated-find', '--note', 'Small fixed array'],
    { encoding: 'utf8', env: { ...process.env, AI_AGENT: '1' } },
  );
  assert.equal(fpRun.status, 0);
  assert.ok(fpRun.stdout.includes('https://github.com/loadwise-dev/loadwise/issues/new?'));
  assert.ok(fpRun.stdout.includes('Re-run with --open'));
  assert.equal(fpRun.stderr.trim(), '');

  const missingRule = spawnSync(process.execPath, [binEntry, 'report-fp'], { encoding: 'utf8' });
  assert.equal(missingRule.status, 2);

  const helpRun = spawnSync(process.execPath, [binEntry, 'agent', 'prompt', '--help'], { encoding: 'utf8' });
  assert.equal(helpRun.status, 0);
  assert.ok(helpRun.stdout.includes('Usage: loadwise agent prompt'));

  const badCheckers = spawnSync(process.execPath, [binEntry, 'agent', 'prompt', '--checkers', 'perf; rm -rf'], {
    encoding: 'utf8',
  });
  assert.equal(badCheckers.status, 2);

  const hotfixRef = spawnSync(process.execPath, [binEntry, 'agent', 'prompt', '--changed-since', 'release/v1+hotfix'], {
    encoding: 'utf8',
  });
  assert.equal(hotfixRef.status, 0);
  assert.equal(hotfixRef.stdout.split("--changed-since 'release/v1+hotfix'").length - 1, 3);

  const badRef = spawnSync(process.execPath, [binEntry, 'agent', 'prompt', '--changed-since', 'main && id'], {
    encoding: 'utf8',
  });
  assert.equal(badRef.status, 2);
});

test('isAgentSession recognizes all supported AI coding tool markers', () => {
  for (const key of ['CLAUDECODE', 'WINDSURF_AGENT', 'CLINE_ACTIVE', 'ROO_CODE', 'AIDER'] as const) {
    assert.equal(isAgentSession({ [key]: '1' }), true);
  }
  assert.equal(isAgentSession({}), false);
});

test('sanitizeFpText redacts additional DB URLs, GitHub PATs, OpenAI keys, AWS/Slack/JWT, env vars, relative paths, and caps length', () => {
  const raw = [
    'mysql://admin:pw@rds.internal/app',
    'mongodb://root:pw@mongo.local/db',
    'redis://default:pw@cache.local:6379',
    'https://tok:sec@git.internal/repo',
    'github_pat_1234567890abcdef',
    'sk-proj1234567890abcdef',
    'AKIAIOSFODNN7EXAMPLE',
    'xoxb-1234567890-abcdef',
    'eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.sig',
    'API_TOKEN=supersecret123',
    '/Volumes/work/app/x.ts',
    'src/billing/db.ts',
    'x'.repeat(500),
  ].join('\n');
  const cleaned = sanitizeFpText(raw);
  assert.ok(!cleaned.includes('\n'));
  assert.ok(!cleaned.includes('pw@'));
  assert.ok(!cleaned.includes('github_pat_'));
  assert.ok(!cleaned.includes('sk-proj'));
  assert.ok(!cleaned.includes('AKIAIOSFODNN7EXAMPLE'));
  assert.ok(!cleaned.includes('xoxb-1234567890-abcdef'));
  assert.ok(!cleaned.includes('eyJhbGciOiJIUzI1NiIs'));
  assert.ok(!cleaned.includes('supersecret123'));
  assert.ok(!cleaned.includes('/Volumes/work/app/x.ts'));
  assert.ok(!cleaned.includes('src/billing/db.ts'));
  assert.ok(cleaned.length <= 400);
});
