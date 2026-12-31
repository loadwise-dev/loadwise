import assert from 'node:assert/strict';
import { execFile, spawnSync } from 'node:child_process';
import { createServer } from 'node:http';
import fs from 'node:fs';
import { SourceMap } from 'node:module';
import path from 'node:path';
import test from 'node:test';
import { checkCrashFlag } from '../../lib/shared/check-options.js';
import { packageRoot } from '../../lib/shared/package-root.js';
import { tempDirectory } from './temp-project.js';
import {
  buildEnvelope,
  describeCrash,
  isExpectedCliError,
  parseSentryDsn,
  reportCrash,
  resolveCrashReportTarget,
} from '../../lib/shared/system/sentry.js';

test('parseSentryDsn parses valid Sentry DSNs and rejects malformed ones', () => {
  const eu = parseSentryDsn('https://abc123@o4512506230603776.ingest.de.sentry.io/4512506234273872');
  assert.deepEqual(eu?.envelopeUrl, 'https://o4512506230603776.ingest.de.sentry.io/api/4512506234273872/envelope/');
  assert.match(eu?.authHeader ?? '', /^Sentry sentry_version=7, sentry_client=loadwise\/.+, sentry_key=abc123$/);

  assert.equal(parseSentryDsn(''), null);
  assert.equal(parseSentryDsn('not-a-url'), null);
  assert.equal(parseSentryDsn('https://o1.ingest.sentry.io/123'), null);
  assert.equal(parseSentryDsn('https://key@o1.ingest.sentry.io/not-numeric'), null);
  assert.equal(parseSentryDsn('http://key@o1.ingest.sentry.io/123'), null);
  assert.equal(parseSentryDsn('http://key@127.example.test/123'), null);
  for (const host of ['localhost', '127.0.0.1', '127.0.0.2', '[::1]']) {
    assert.equal(parseSentryDsn(`http://key@${host}:3000/123`)?.envelopeUrl, `http://${host}:3000/api/123/envelope/`);
  }
});

test('isExpectedCliError filters user CLI usage and validation errors', () => {
  assert.equal(isExpectedCliError(new Error('Usage: loadwise --version')), true);
  assert.equal(isExpectedCliError(new Error('Unknown option: --bad')), true);
  assert.equal(isExpectedCliError(new Error('Choose either --staged or --changed-since.')), true);
  assert.equal(isExpectedCliError(new Error('Project directory "./nope" does not exist.')), true);
  assert.equal(isExpectedCliError(new Error('Project directory "a.txt" is not a directory.')), true);
  assert.equal(isExpectedCliError(new Error('--yes is only valid with --fix.')), true);
  assert.equal(isExpectedCliError(new Error('Cannot find config file foo.json')), true);
  assert.equal(
    isExpectedCliError(new Error("error TS5108: Option 'moduleResolution=Classic' has been removed.")),
    true,
  );
  assert.equal(isExpectedCliError(new Error('Expected an existing JS or TS source file: foo')), true);
  assert.equal(isExpectedCliError(new Error('--fail-on must be all or contract.')), true);
  assert.equal(
    isExpectedCliError(
      new Error(
        'The Sublime package link at /pkg/Loadwise has a missing target. Remove the stale link and rerun setup.',
      ),
    ),
    true,
  );
  assert.equal(isExpectedCliError(new TypeError("Cannot read properties of undefined (reading 'foo')")), false);
  assert.equal(
    isExpectedCliError(new Error("Cannot find module './missing.js' imported from /app/bin/loadwise.js")),
    false,
  );
});

test('buildEnvelope emits a 3-line envelope with a built-in exception category and Loadwise locations', () => {
  const err = new TypeError('Bad config at C:\\Users\\Alice\\repo\\loadwise.config.json');
  const loadwiseFile = path.join(packageRoot, 'dist', 'lib', 'shared', 'check.js');
  err.stack = [
    'TypeError: private exception detail',
    `    at secretFunction (${loadwiseFile}:42:10)`,
    '    at secretCaller (/Users/bob/private-project/dist/server.js:12:3)',
  ].join('\n');
  const env = buildEnvelope(err, 'perf', '0.6.2', { environment: 'ci', eventId: '0123456789abcdef0123456789abcdef' });
  const lines = env.trim().split('\n');
  assert.equal(lines.length, 3);

  const header = JSON.parse(lines[0]);
  const itemHeader = JSON.parse(lines[1]);
  const payload = JSON.parse(lines[2]);

  assert.equal(header.event_id, '0123456789abcdef0123456789abcdef');
  assert.equal(itemHeader.type, 'event');
  assert.equal(payload.release, 'loadwise@0.6.2');
  assert.equal(payload.environment, 'ci');
  assert.equal(payload.tags.command, 'perf');
  assert.equal(payload.server_name, undefined);
  assert.equal(payload.exception.values[0].type, 'TypeError');
  assert.equal(payload.exception.values[0].value, 'Unexpected Loadwise error');
  assert.deepEqual(payload.exception.values[0].stacktrace.frames, [
    {
      filename: 'dist/lib/shared/check.js',
      abs_path: 'app:///dist/lib/shared/check.js',
      in_app: true,
      lineno: 42,
      colno: 10,
    },
  ]);
  assert.doesNotMatch(env, /private|secret|Alice/);

  const customError = new Error('local source detail');
  customError.name = 'custom private name';
  const customEnvelope = buildEnvelope(customError, 'check', '0.6.2');
  assert.equal(JSON.parse(customEnvelope.split('\n')[2]).exception.values[0].type, 'Error');
  assert.doesNotMatch(customEnvelope, /local source detail|custom private name/);
});

test('release maps resolve the shipped JavaScript coordinates to the original Loadwise source', (context) => {
  const scratch = tempDirectory(context, 'loadwise-sentry-map-');
  const modulePath = 'lib/shared/system/heap-limit';
  const source = path.join(packageRoot, modulePath + '.ts');
  const generated = modulePath + '.js';
  const config = path.join(scratch, 'tsconfig.json');
  fs.writeFileSync(
    config,
    JSON.stringify({
      extends: path.join(packageRoot, 'tsconfig.sentry.json'),
      compilerOptions: {
        outDir: scratch,
        tsBuildInfoFile: path.join(scratch, 'build.info'),
        typeRoots: [path.join(packageRoot, 'node_modules/@types')],
      },
      include: [],
      files: [source],
    }),
  );
  const compile = spawnSync(
    process.execPath,
    [path.join(packageRoot, 'node_modules/typescript/bin/tsc'), '-p', config],
    { encoding: 'utf8' },
  );
  assert.equal(compile.status, 0, compile.stdout + compile.stderr);

  const shipped = fs.readFileSync(path.join(packageRoot, 'dist', generated), 'utf8');
  const artifact = fs.readFileSync(path.join(scratch, generated), 'utf8');
  assert.equal(artifact.replace(/\/\/# sourceMappingURL=[^\n]*\n?$/, ''), shipped);
  const rawMap = JSON.parse(fs.readFileSync(path.join(scratch, generated + '.map'), 'utf8'));
  assert.equal(rawMap.sourceRoot + rawMap.sources[0], 'app:///' + modulePath + '.ts');
  const original = fs.readFileSync(source, 'utf8');
  assert.deepEqual(rawMap.sourcesContent, [original]);
  const token = 'heapFlags(execArgv)';
  const position = (text: string) => {
    const lines = text.split(/\r?\n/);
    const index = lines.findIndex((line) => line.includes(token));
    assert.ok(index >= 0);
    return { line: index + 1, column: lines[index].indexOf(token) + 1 };
  };
  const compiled = position(shipped);
  const mapped = new SourceMap(rawMap).findOrigin(compiled.line, compiled.column);
  assert.ok('lineNumber' in mapped);
  assert.deepEqual({ line: mapped.lineNumber, column: mapped.columnNumber }, position(original));
});

test('reportCrash returns false without making network calls when DSN is missing or invalid', async () => {
  const prevDsn = process.env.LOADWISE_SENTRY_DSN;
  const prevReports = process.env.LOADWISE_CRASH_REPORTS;
  delete process.env.LOADWISE_SENTRY_DSN;
  delete process.env.LOADWISE_CRASH_REPORTS;
  try {
    assert.equal(await reportCrash(new Error('ignored'), 'check', undefined), false);
    assert.equal(await reportCrash(new Error('ignored'), 'check', ''), false);
    assert.equal(await reportCrash(new Error('ignored'), 'check', 'invalid-dsn'), false);
  } finally {
    if (prevDsn === undefined) delete process.env.LOADWISE_SENTRY_DSN;
    else process.env.LOADWISE_SENTRY_DSN = prevDsn;
    if (prevReports === undefined) delete process.env.LOADWISE_CRASH_REPORTS;
    else process.env.LOADWISE_CRASH_REPORTS = prevReports;
  }
});

test('resolveCrashReportTarget stays off by default and enables bundled target on opt-in', () => {
  assert.equal(resolveCrashReportTarget({ env: {} }), null);
  const viaFlag = resolveCrashReportTarget({ flagEnabled: true, env: {} });
  assert.match(
    viaFlag?.envelopeUrl ?? '',
    /^https:\/\/o4512506230603776\.ingest\.de\.sentry\.io\/api\/4512506234273872\/envelope\/$/,
  );
  const viaEnv = resolveCrashReportTarget({ env: { LOADWISE_CRASH_REPORTS: '1' } });
  assert.equal(viaEnv?.envelopeUrl, viaFlag?.envelopeUrl);
  const custom = resolveCrashReportTarget({
    flagEnabled: true,
    env: { LOADWISE_SENTRY_DSN: 'https://custom@o1.ingest.sentry.io/99' },
  });
  assert.equal(custom?.envelopeUrl, 'https://o1.ingest.sentry.io/api/99/envelope/');
});

test('an explicit off wins over a custom destination, and the flag of one run wins over both', () => {
  const LOADWISE_SENTRY_DSN = 'https://custom@o1.ingest.sentry.io/99';
  for (const LOADWISE_CRASH_REPORTS of ['0', 'false']) {
    const env = { LOADWISE_SENTRY_DSN, LOADWISE_CRASH_REPORTS };
    assert.equal(resolveCrashReportTarget({ env }), null);
    assert.match(resolveCrashReportTarget({ env, flagEnabled: true })?.envelopeUrl ?? '', /\/99\/envelope\/$/);
  }
  for (const LOADWISE_CRASH_REPORTS of ['', undefined, '1'])
    assert.ok(resolveCrashReportTarget({ env: { LOADWISE_SENTRY_DSN, LOADWISE_CRASH_REPORTS } }));
});

test('crash reporting treats its opt-in as a global prefix and preserves subcommand arguments', () => {
  const binEntry = path.join(packageRoot, 'dist', 'bin', 'loadwise.js');
  const run = (args: string[]) => spawnSync(process.execPath, [binEntry, ...args], { encoding: 'utf8' });

  assert.equal(run(['--report-crashes', '--version']).status, 0);

  const positional = run(['check', '--only', 'a11y', '--', '--report-crashes']);
  assert.equal(positional.status, 2);
  assert.match(positional.stderr, /No such project directory: --report-crashes/);

  const ambiguous = run(['report-fp', '--rule', 'array-repeated-find', '--expected', '--report-crashes']);
  assert.equal(ambiguous.status, 2);
  assert.match(ambiguous.stderr, /argument is ambiguous/);

  const explicit = run(['report-fp', '--rule', 'array-repeated-find', '--expected=--report-crashes']);
  assert.equal(explicit.status, 0);
  assert.match(explicit.stdout, /expected=--report-crashes/);
});

test('reportCrash never follows a redirect from the configured loopback endpoint', async (context) => {
  const requests: (string | undefined)[] = [];
  const server = createServer((request, response) => {
    requests.push(request.url);
    if (request.url === '/api/123/envelope/') {
      response.writeHead(307, { Location: '/other-destination' });
    }
    response.end();
  });
  await new Promise<void>((resolve) => server.listen(0, '127.0.0.1', resolve));
  const address = server.address();
  assert.ok(address && typeof address !== 'string');
  context.after(
    () => new Promise<void>((resolve, reject) => server.close((error) => (error ? reject(error) : resolve()))),
  );

  const sent = await reportCrash(new Error('loopback test'), 'check', `http://key@127.0.0.1:${address.port}/123`);
  assert.equal(sent, false);
  assert.deepEqual(requests, ['/api/123/envelope/']);
});

test('global crash handlers explain failures on stderr regardless of telemetry delivery', () => {
  const moduleUrl = new URL('../../lib/shared/system/sentry.js', import.meta.url).href;
  for (const trigger of ['throw new Error(message)', 'Promise.reject(message)']) {
    for (const delivery of ['return {ok:true}', 'throw new Error("offline")']) {
      const script = [
        `import {installGlobalCrashHandlers, parseSentryDsn} from ${JSON.stringify(moduleUrl)};`,
        `globalThis.fetch = async () => { ${delivery} };`,
        "installGlobalCrashHandlers('check', parseSentryDsn('http://test@127.0.0.1/1'));",
        "const message = 'fixture' + String.fromCharCode(27) + ' failed';",
        `setImmediate(() => { ${trigger}; });`,
      ].join('\n');
      const child = spawnSync(process.execPath, ['--input-type=module', '-e', script], { encoding: 'utf8' });
      assert.equal(child.status, 2, child.stderr);
      assert.equal(child.stdout, '');
      assert.equal(child.stderr.trim(), 'Unexpected Loadwise error: fixture\uFFFD failed');
    }
  }
});

test('only the first fatal event reports during a concurrent crash flush', () => {
  const moduleUrl = new URL('../../lib/shared/system/sentry.js', import.meta.url).href;
  const script = [
    'import {installGlobalCrashHandlers, parseSentryDsn} from ' + JSON.stringify(moduleUrl) + ';',
    'globalThis.fetch = async () => ({ok:true});',
    "installGlobalCrashHandlers('check', parseSentryDsn('http://test@127.0.0.1/1'));",
    "process.emit('uncaughtException', new Error('first'));",
    "process.emit('unhandledRejection', new Error('second'));",
    "process.emit('uncaughtException', new Error('third'));",
  ].join('\n');
  const child = spawnSync(process.execPath, ['--input-type=module', '-e', script], { encoding: 'utf8' });
  assert.equal(child.status, 2, child.stderr);
  assert.equal(child.stderr.trim(), 'Unexpected Loadwise error: first');
});

test('CLI error display and classification tolerate thrown values without a string conversion', () => {
  const thrown = Object.create(null);
  assert.equal(describeCrash(thrown), 'unprintable error value');
  assert.equal(isExpectedCliError(thrown), false);
});

test('global crash handlers still exit with status 2 when the thrown value cannot be converted to a string', () => {
  const moduleUrl = new URL('../../lib/shared/system/sentry.js', import.meta.url).href;
  const script = [
    `import {installGlobalCrashHandlers, parseSentryDsn} from ${JSON.stringify(moduleUrl)};`,
    'globalThis.fetch = async () => ({ok:true});',
    "installGlobalCrashHandlers('check', parseSentryDsn('http://test@127.0.0.1/1'));",
    'setImmediate(() => { throw Object.create(null); });',
  ].join('\n');
  const child = spawnSync(process.execPath, ['--input-type=module', '-e', script], { encoding: 'utf8' });
  assert.equal(child.status, 2, child.stderr);
  assert.equal(child.stderr.trim(), 'Unexpected Loadwise error: unprintable error value');
});

test('isExpectedCliError classifies CliUsageError regardless of message wording and rejects unexpected errors', async () => {
  const { CliUsageError, isExpectedCliError } = await import('../../lib/shared/system/sentry.js');
  assert.equal(isExpectedCliError(new CliUsageError('--only needs at least one finding id.')), true);
  assert.equal(isExpectedCliError(new CliUsageError('--engine must be auto or go.')), true);
  assert.equal(isExpectedCliError(new CliUsageError('arbitrary validation wording')), true);
  assert.equal(isExpectedCliError(new TypeError('Cannot read properties of undefined')), false);
});

test('a missing project directory is an expected usage error, not a crash to report', async () => {
  const { isExpectedCliError } = await import('../../lib/shared/system/sentry.js');
  assert.equal(isExpectedCliError(new Error('No such project directory: ./missing')), true);
});

test('an invalid watch option is a usage error, not a crash to report', () => {
  const binEntry = path.join(packageRoot, 'dist', 'bin', 'loadwise.js');
  for (const [args, message] of [
    [['--watch', '--only', ','], /--only needs at least one name/],
    [['--engine', 'js'], /The TypeScript engine was removed/],
  ] as const) {
    const run = spawnSync(process.execPath, [binEntry, 'check', ...args], {
      cwd: packageRoot,
      encoding: 'utf8',
      timeout: 30_000,
      windowsHide: true,
    });
    assert.equal(run.status, 2, run.stderr);
    assert.match(run.stderr, message);
    assert.doesNotMatch(run.stderr, /Unexpected Loadwise error/);
  }
});

test('check crash opt-in follows explicit and implicit dispatch and honors the option terminator', () => {
  assert.equal(checkCrashFlag(['check', '.', '--report-crashes']), true);
  assert.equal(checkCrashFlag(['.', '--report-crashes']), true);
  assert.equal(checkCrashFlag(['check', '.', '--', '--report-crashes']), false);
  assert.equal(checkCrashFlag(['.', '--', '--report-crashes']), false);
  assert.equal(checkCrashFlag(['.', '--workspace', '--report-crashes']), false);
  assert.equal(checkCrashFlag(['fix', '.', '--report-crashes']), false);
  assert.equal(checkCrashFlag(['editor', '--report-crashes']), false);
});

test('check accepts crash-reporting flags and keeps option values unambiguous', () => {
  const binEntry = path.join(packageRoot, 'dist', 'bin', 'loadwise.js');
  const directory = path.join(packageRoot, 'a-project-that-does-not-exist');
  const run = (...args: string[]) => spawnSync(process.execPath, [binEntry, ...args], { encoding: 'utf8' });

  for (const command of [[], ['check']]) {
    const scoped = run(...command, directory, '--report-crashes');
    assert.equal(scoped.status, 2);
    assert.match(scoped.stderr, /Expected a project directory|No such project directory/);
  }

  const help = run('check', '--report-crashes', '--help');
  assert.equal(help.status, 0, help.stderr);
  assert.match(help.stdout, /Usage: loadwise check/);

  const ambiguous = run('check', '--workspace', '--report-crashes', directory);
  assert.equal(ambiguous.status, 2);
  assert.match(ambiguous.stderr, /argument is ambiguous/);
});

test('invalid maintainability worker limits do not send crash reports', { timeout: 45_000 }, async (context) => {
  let attempts = 0;
  const sink = createServer((request, response) => {
    attempts += 1;
    request.resume();
    response.end();
  });
  await new Promise<void>((resolve) => sink.listen(0, '127.0.0.1', resolve));
  context.after(() => new Promise<void>((resolve) => sink.close(() => resolve())));
  const endpoint = sink.address();
  assert.ok(endpoint && typeof endpoint !== 'string');
  const root = tempDirectory(context, 'loadwise-invalid-maint-workers-');
  fs.writeFileSync(path.join(root, 'index.ts'), 'export const count = 1;');
  const cli = path.resolve(import.meta.dirname, '../../bin/loadwise.js');
  const env: NodeJS.ProcessEnv = {
    ...process.env,
    LOADWISE_AGENT: '0',
    LOADWISE_MAINT_WORKERS: 'bogus',
    LOADWISE_SENTRY_DSN: 'http://fixture@127.0.0.1:' + endpoint.port + '/1',
  };
  // Crash delivery is normally disabled for Node test subprocesses.
  delete env.NODE_TEST_CONTEXT;
  for (const args of [
    ['maint', '--json'],
    ['check', '--only', 'maint', '--json'],
  ]) {
    const result = await new Promise<{ status: string | number | undefined; stdout: string; stderr: string }>(
      (resolve) => {
        execFile(
          process.execPath,
          [cli, ...args],
          { cwd: root, env, timeout: 20_000, windowsHide: true },
          (error, stdout, stderr) => resolve({ status: error?.code ?? 0, stdout, stderr }),
        );
      },
    );
    assert.equal(result.status, 2, result.stderr);
    assert.match(result.stderr, /LOADWISE_MAINT_WORKERS must be a positive integer/);
    if (args[0] === 'check') assert.equal(JSON.parse(result.stdout).maintainability, null);
  }
  assert.equal(attempts, 0);
});

test('a missing ref or first commit is a user mistake, and a stopped Git is not', () => {
  const prefix = '--changed-since could not read git changes: ';
  for (const reason of [
    'Git cannot find the commit or branch `nope`. Check the name.',
    'the current branch has no commit yet. Make a first commit.',
  ])
    assert.equal(isExpectedCliError(new Error(prefix + reason)), true, reason);
  assert.equal(isExpectedCliError(new Error(prefix + 'git was stopped by SIGKILL')), false);
});
