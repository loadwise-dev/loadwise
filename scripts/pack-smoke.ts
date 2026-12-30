// Installs the packed tarball into a fresh project and runs the installed CLI, polyglot rules and edit hook, which the
// tests, run from the checkout, cannot see.
// Only a release tarball names the engine packages, and install-smoke.mjs covers those, so this uses the built engine.
// Usage: npm run build && npm run build:engine && node dist/scripts/pack-smoke.js

import { checkInstalledCommands } from './pack-commands.js';
import { parseSmokeArguments, runEnvironmentChecks } from './pack-smoke-environments.js';
import fs from 'node:fs';
import { createRequire } from 'node:module';
import os from 'node:os';
import path from 'node:path';
import { spawnSync } from 'node:child_process';
import type { SpawnSyncReturns } from 'node:child_process';
import { packageRoot } from '../lib/shared/package-root.js';
import { resolveEngineBinary } from '../lib/shared/system/engine-binary.js';
import { isRecord } from '../lib/shared/system/is-record.js';
import { requireProgram } from './find-program.js';

const COMMAND_TIMEOUT_MS = 5 * 60 * 1000;
const FETCH_RETRIES = 5;
const NETWORK_FAILURE = /EIDLETIMEOUT|ETIMEDOUT|ECONNRESET|ECONNREFUSED|ENOTFOUND|EAI_AGAIN|ESOCKETTIMEDOUT|network/i;
const MAX_OUTPUT_BYTES = 64 * 1024 * 1024;
const POLYGLOT_FILE = 'src/load.py';

// The lookup rule treats a UI file's arrays as bounded, so the component sits in its own file.
const FIXTURES: Record<string, string> = {
  'src/orders.ts': `type Order = { id: number; customerId: number };
type Customer = { id: number; name: string };

export function customerNames(orders: Order[], customers: Customer[]): string[] {
  return orders.map((order) => customers.find((customer) => customer.id === order.customerId)?.name ?? 'Unknown');
}

export function checkedTotal(total: number): number {
  if (total < 0) throw 'negative total';
  return total;
}

process.env.NODE_TLS_REJECT_UNAUTHORIZED = '0';
// @ts-ignore
export const legacy: number = 'legacy';
`,
  'src/avatar.tsx': `export function Avatar() {
  return <img src="avatar.png" />;
}
`,
  [POLYGLOT_FILE]: `import pickle


def load(data):
    try:
        return pickle.loads(data)
    except:
        return None


def squares(values):
    result = []
    for value in values:
        result = result + [value * value]
    return result


def filled_cells(rows):
    found = []
    for row in rows:
        if row:
            for cell in row:
                if cell:
                    found.append(cell)
    return found
`,
};

const EXPECTED_CHECK_RULES = {
  performance: 'array-repeated-find',
  reliability: 'throw-non-error',
  maintainability: 'ts-suppression-without-reason',
  security: 'tls-verification-disabled',
  accessibility: 'a11y-img-missing-alt',
} as const;

// Rules the strict default hides until labelled evidence admits them; the fixtures need them shown.
const HIDDEN_BY_DEFAULT_RULES = [
  EXPECTED_CHECK_RULES.performance,
  EXPECTED_CHECK_RULES.reliability,
  EXPECTED_CHECK_RULES.security,
];

// The maintainability checker scans non-JavaScript files inside `check` itself.
const EXPECTED_CHECK_POLYGLOT_RULE = 'deep-control-flow';

const POLYGLOT_RULE_FILES = [
  'polyglot/maintainability/sgconfig.yml',
  'polyglot/maintainability/sgconfig-cpp-headers.yml',
  ...['performance', 'reliability', 'security'].flatMap((pillar) => [
    `polyglot/${pillar}/sgconfig.yml`,
    `polyglot/${pillar}/rules/python.yml`,
  ]),
];

// The hook scans maintainability through `--changed-since HEAD`, which needs Git history the temp project lacks.
const EXPECTED_HOOK_RULES: Record<string, readonly string[]> = {
  'src/orders.ts': [EXPECTED_CHECK_RULES.performance, EXPECTED_CHECK_RULES.reliability, EXPECTED_CHECK_RULES.security],
  'src/avatar.tsx': [EXPECTED_CHECK_RULES.accessibility],
};

function describe(result: SpawnSyncReturns<string>): string {
  const output = [result.stderr, result.stdout].filter(Boolean).join('\n').trim();
  const status = result.error ? result.error.message : `exit ${result.status ?? result.signal}`;
  return output ? `${status}\n${output.slice(-4000)}` : status;
}

// A timeout or registry network error is worth one more try; a real install error would only fail again.
export function isNetworkFailure(result: SpawnSyncReturns<string>): boolean {
  if (result.status === 0) return false;
  if (result.error && 'code' in result.error && result.error.code === 'ETIMEDOUT') return true;
  return NETWORK_FAILURE.test([result.stderr, result.stdout].filter(Boolean).join('\n'));
}

export function installWithRetry(
  install: () => SpawnSyncReturns<string>,
  describeFailure: (result: SpawnSyncReturns<string>) => string,
): SpawnSyncReturns<string> {
  const first = install();
  if (!isNetworkFailure(first)) return first;
  console.warn(`npm install hit a network failure, retrying once:\n${describeFailure(first)}`);
  return install();
}

function parseJson(text: string, label: string): unknown {
  try {
    return JSON.parse(text);
  } catch {
    throw new Error(`${label} did not print JSON:\n${text.slice(0, 2000)}`);
  }
}

function windowsNpmCli(): string {
  const isFile = (candidate: string): boolean => {
    try {
      return fs.statSync(candidate).isFile();
    } catch {
      return false;
    }
  };
  // npm scripts carry the CLI path selected by their launcher, including custom shims.
  const currentNpm = process.env.npm_execpath;
  if (currentNpm && path.isAbsolute(currentNpm) && path.basename(currentNpm) === 'npm-cli.js' && isFile(currentNpm)) {
    return currentNpm;
  }
  // For direct runs, use the first npm.cmd on PATH. Its layout may require a launcher to select the CLI.
  const pathNpm = (process.env.PATH ?? '')
    .split(path.delimiter)
    .map((directory) => directory.replace(/^"(.*)"$/, '$1'))
    .find((directory) => path.isAbsolute(directory) && isFile(path.join(directory, 'npm.cmd')));
  const npmCli = path.join(pathNpm ?? path.dirname(process.execPath), 'node_modules', 'npm', 'bin', 'npm-cli.js');
  if (isFile(npmCli)) return npmCli;
  if (pathNpm) {
    throw new Error(
      `Could not find npm-cli.js beside ${path.join(pathNpm, 'npm.cmd')}. Run npm run pack:smoke with your npm launcher.`,
    );
  }
  throw new Error(
    'Package smoke needs npm. Install npm alongside Node.js or run npm run pack:smoke with your npm launcher.',
  );
}

export function runNpm(args: readonly string[], cwd: string, env = process.env): SpawnSyncReturns<string> {
  const options = {
    env,
    cwd,
    encoding: 'utf8',
    timeout: COMMAND_TIMEOUT_MS,
    maxBuffer: MAX_OUTPUT_BYTES,
    shell: false,
  } as const;
  if (process.platform !== 'win32') return spawnSync(requireProgram('npm'), args, options);
  // Launch npm's JavaScript entry to preserve arguments without cmd.exe expansion.
  return spawnSync(process.execPath, [windowsNpmCli(), ...args], options);
}

function runNode(args: readonly string[], cwd: string, input?: string): SpawnSyncReturns<string> {
  return spawnSync(process.execPath, args, {
    cwd,
    input,
    encoding: 'utf8',
    timeout: COMMAND_TIMEOUT_MS,
    maxBuffer: MAX_OUTPUT_BYTES,
    shell: false,
    windowsHide: true,
    env: { ...process.env, LOADWISE_HOOK_TIMEOUT_MS: String(COMMAND_TIMEOUT_MS) },
  });
}

function findingList(report: unknown, label: string): { ruleId: string; file: string }[] {
  if (!isRecord(report) || !Array.isArray(report.findings)) throw new Error(`${label} has no findings array`);
  return report.findings.map((finding: unknown) => {
    if (!isRecord(finding) || typeof finding.ruleId !== 'string')
      throw new Error(`${label} has a finding without a ruleId`);
    return { ruleId: finding.ruleId, file: typeof finding.file === 'string' ? finding.file : '' };
  });
}

function findingRules(report: unknown, label: string): string[] {
  return findingList(report, label).map((finding) => finding.ruleId);
}

function expectRule(rules: readonly string[], ruleId: string, label: string): void {
  if (!rules.includes(ruleId)) throw new Error(`${label}: expected ${ruleId}, got [${rules.join(', ')}]`);
}

function step(name: string, action: () => void): void {
  const started = performance.now();
  action();
  console.log(`ok   ${name} (${((performance.now() - started) / 1000).toFixed(1)} s)`);
}

function packTarball(destination: string): string {
  if (!fs.existsSync(path.join(packageRoot, 'dist', 'bin', 'loadwise.js'))) {
    throw new Error('dist/bin/loadwise.js is missing: run npm run build first');
  }
  // The build already ran; the prepack build would only repeat it.
  const pack = runNpm(['pack', '--json', '--ignore-scripts', '--pack-destination', destination], packageRoot);
  if (pack.status !== 0) throw new Error(`npm pack failed: ${describe(pack)}`);
  const report = parseJson(pack.stdout, 'npm pack --json');
  if (!Array.isArray(report) || !isRecord(report[0])) throw new Error('npm pack returned no package');
  const filename = report[0].filename;
  if (typeof filename !== 'string') throw new Error(`npm pack --json reported no filename:\n${pack.stdout}`);
  console.log(
    'Tarball bytes (compressed / unpacked), entries:',
    report[0].size,
    report[0].unpackedSize,
    report[0].entryCount,
  );
  const tarball = path.join(destination, path.basename(filename));
  if (!fs.existsSync(tarball)) throw new Error(`npm pack did not write ${tarball}`);
  return tarball;
}

function createProject(project: string, tarball: string, omitOptional = false): void {
  fs.mkdirSync(path.join(project, 'src'));
  fs.writeFileSync(
    path.join(project, 'package.json'),
    JSON.stringify({ name: 'loadwise-pack-smoke', version: '1.0.0', private: true, type: 'module' }, null, 2) + '\n',
  );
  for (const [file, text] of Object.entries(FIXTURES)) fs.writeFileSync(path.join(project, file), text);
  // In the default install, optional dependencies stay in: they carry the ast-grep binary the polyglot rules run on, as in a user's install,
  // and without it every Python check skips. The Go engine is the built one this script names. CI's `npm ci` has already
  // cached the same versions, so --prefer-offline needs no network for them.
  const install = installWithRetry(
    () =>
      runNpm(
        [
          'install',
          tarball,
          '--no-audit',
          '--no-fund',
          '--ignore-scripts',
          '--prefer-offline',
          omitOptional ? '--omit=optional' : '--include=optional',
          `--fetch-retries=${FETCH_RETRIES}`,
          '--no-package-lock',
        ],
        project,
      ),
    describe,
  );
  if (install.status !== 0) throw new Error(`npm install of the tarball failed: ${describe(install)}`);
}

function enableUnprovenRules(project: string): void {
  fs.writeFileSync(path.join(project, 'loadwise.config.json'), JSON.stringify({ showUnprovenRules: true }) + '\n');
}

function installedBytes(directory: string): number {
  let total = 0;
  for (const entry of fs.readdirSync(directory, { withFileTypes: true })) {
    const filename = path.join(directory, entry.name);
    if (entry.isFile()) total += fs.statSync(filename).size;
    else if (entry.isDirectory()) total += installedBytes(filename);
  }
  return total;
}

export function checkInstalledAssets(project: string): void {
  // Resolve from the consumer so the checkout's own package exports cannot satisfy a missing asset.
  const consumer = createRequire(path.join(project, 'package.json'));
  const installed = fs.realpathSync(path.join(project, 'node_modules', 'loadwise'));
  const schemas = fs.readdirSync(path.join(packageRoot, 'schema')).filter((name) => name.endsWith('.schema.json'));
  const paths = [
    'package.json',
    'examples/slow.ts',
    'examples/tsconfig.json',
    'examples/clean/source.ts',
    'examples/clean/avatar.html',
    'examples/clean/tsconfig.json',
    ...schemas.map((name) => 'schema/' + name),
  ];
  for (const relative of paths) {
    const specifier = 'loadwise/' + relative;
    const resolved = consumer.resolve(specifier);
    if (path.relative(installed, resolved) !== path.normalize(relative))
      throw new Error(`${specifier} resolved to the wrong file: ${resolved}`);
    const text = fs.readFileSync(resolved, 'utf8');
    if (!text.trim()) throw new Error(`${specifier} is empty`);
    if (relative.startsWith('schema/')) {
      const schema = parseJson(text, specifier);
      if (!isRecord(schema) || typeof schema.$schema !== 'string') throw new Error(`${specifier} is not a JSON Schema`);
    }
  }
}

function checkInstalledTypes(project: string): void {
  const consumer = path.join(project, 'consumer.mts');
  fs.writeFileSync(
    consumer,
    `
    import { scan, type ImpactLevel, type ScanOptions } from 'loadwise';
    const options: ScanOptions = {checkers: ['perf','maint']};
    const result = await scan(options);
    if (result.status === 'invalid-input') {
      const code: 2 = result.exitCode;
      // @ts-expect-error invalid input has no report
      result.report;
    } else if (result.status === 'complete') {
      const code: 0 | 1 = result.exitCode;
      const checker = result.report.performance;
      for (const finding of checker?.findings ?? []) {
        const level: ImpactLevel | undefined = finding.impactLevel;
        const reason: string | undefined = finding.contextualReason;
        const review: boolean | undefined = finding.fix?.requiresReview;
        const change: string | undefined = finding.fix?.changes[0]?.before;
      }
      const skipped: readonly string[] | undefined = result.report.maintainability?.skippedRules;
    } else {
      const status = result.report?._coverage?.performance?.status;
    }
    // @ts-expect-error reject unrecognized checker names
    await scan({checkers:['wrong']});
  `,
  );
  try {
    const compiler = path.join(packageRoot, 'node_modules', 'typescript', 'bin', 'tsc');
    const result = runNode(
      [
        compiler,
        '--noEmit',
        '--strict',
        '--noUncheckedIndexedAccess',
        '--module',
        'NodeNext',
        '--moduleResolution',
        'NodeNext',
        '--target',
        'ES2022',
        consumer,
      ],
      project,
    );
    if (result.status !== 0) throw new Error('Installed declaration check failed: ' + describe(result));
  } finally {
    fs.unlinkSync(consumer);
  }
}

function checkBinShim(project: string): void {
  const version = runNpm(['exec', '--no', '--', 'loadwise', '--version'], project);
  const expected = parseJson(fs.readFileSync(path.join(packageRoot, 'package.json'), 'utf8'), 'package.json');
  if (version.status !== 0) throw new Error(`npm exec loadwise --version failed: ${describe(version)}`);
  if (!isRecord(expected) || version.stdout.trim() !== expected.version) {
    throw new Error(`npm exec loadwise --version printed ${version.stdout.trim()}`);
  }
}

function checkNodeScan(project: string): void {
  const script = [
    "import { scan } from 'loadwise';",
    "const result = await scan({ checkers: ['performance'] });",
    'console.log(JSON.stringify(result));',
  ].join('\n');
  const output = runNode(['--input-type=module', '-e', script], project);
  if (output.status !== 0) throw new Error(`Node scan import failed: ${describe(output)}`);
  const result = parseJson(output.stdout, 'loadwise');
  if (!isRecord(result) || result.status !== 'complete' || result.exitCode !== 1 || !isRecord(result.report))
    throw new Error(`Node scan returned an unexpected result: ${output.stdout}`);
  expectRule(
    findingRules(result.report.performance, 'Node scan performance'),
    EXPECTED_CHECK_RULES.performance,
    'Node scan',
  );
}

// Runs before the project opts in, so it fails if a detector rule stops being hidden by the strict default.
function checkStrictDefaults(cli: string, project: string): void {
  const check = runNode([cli, 'check', '--json'], project);
  if (check.status !== 0 && check.status !== 1) throw new Error(`loadwise check --json failed: ${describe(check)}`);
  const report = parseJson(check.stdout, 'loadwise check --json');
  if (!isRecord(report)) throw new Error('loadwise check --json did not print an object');
  const reported = Object.entries(report).flatMap(([pillar, section]) =>
    isRecord(section) && Array.isArray(section.findings) ? findingRules(section, `strict default ${pillar}`) : [],
  );
  const shown = HIDDEN_BY_DEFAULT_RULES.filter((ruleId) => reported.includes(ruleId));
  if (shown.length) throw new Error(`the strict default should hide ${shown.join(', ')}`);
}

function checkAllPillars(cli: string, project: string): void {
  const check = runNode([cli, 'check', '--json'], project);
  if (check.status !== 1) throw new Error(`loadwise check --json should exit 1 with findings: ${describe(check)}`);
  const report = parseJson(check.stdout, 'loadwise check --json');
  if (!isRecord(report)) throw new Error('loadwise check --json did not print an object');
  for (const [pillar, ruleId] of Object.entries(EXPECTED_CHECK_RULES)) {
    if (!(pillar in report)) throw new Error(`loadwise check --json has no ${pillar} key`);
    expectRule(findingRules(report[pillar], `check ${pillar}`), ruleId, `check ${pillar}`);
  }
  const pythonRules = findingList(report.maintainability, 'check maintainability')
    .filter((finding) => finding.file.replaceAll('\\', '/') === POLYGLOT_FILE)
    .map((finding) => finding.ruleId);
  expectRule(pythonRules, EXPECTED_CHECK_POLYGLOT_RULE, `check maintainability on ${POLYGLOT_FILE}`);
}

function checkPolyglotFiles(project: string): void {
  const installed = path.join(project, 'node_modules', 'loadwise');
  const missing = POLYGLOT_RULE_FILES.filter((file) => !fs.existsSync(path.join(installed, file)));
  if (missing.length) throw new Error(`The installed package lacks polyglot rule files: ${missing.join(', ')}`);
}

// The installed script that `agent init` registers as the Claude Code PostToolUse hook.
function editHookCommand(project: string): string[] {
  const script = path.join(project, 'node_modules', 'loadwise', 'agent', 'hooks', 'check-edited-file.mjs');
  if (!fs.existsSync(script)) throw new Error(`the package has no edit hook script: ${script}`);
  return [script, 'claude'];
}

// Sends the hook the PostToolUse payload of a Write to each fixture file.
function checkEditHook(project: string): void {
  const args = editHookCommand(project);
  for (const [file, ruleIds] of Object.entries(EXPECTED_HOOK_RULES)) {
    const label = `the edit hook on ${file}`;
    const filePath = path.join(project, file);
    const payload = {
      session_id: 'pack-smoke',
      transcript_path: path.join(project, 'transcript.jsonl'),
      cwd: project,
      hook_event_name: 'PostToolUse',
      tool_name: 'Write',
      tool_input: { file_path: filePath, content: FIXTURES[file] },
      tool_response: { filePath, success: true },
    };
    const run = runNode(args, project, JSON.stringify(payload));
    if (run.status !== 0) throw new Error(`${label} should always exit 0: ${describe(run)}`);
    if (!run.stdout.trim()) throw new Error(`${label} found no installed CLI or no findings: ${describe(run)}`);
    const output = parseJson(run.stdout, label);
    if (!isRecord(output) || output.decision !== 'block' || typeof output.reason !== 'string') {
      throw new Error(`${label} printed an unexpected result:\n${run.stdout}`);
    }
    const reason = output.reason;
    for (const ruleId of ruleIds) {
      if (!reason.includes(` ${ruleId} at `)) throw new Error(`${label} did not report ${ruleId}:\n${reason}`);
    }
  }
}

function installedCli(project: string) {
  const home = path.join(path.dirname(project), 'user');
  fs.mkdirSync(home);
  const env = {
    ...process.env,
    HOME: home,
    USERPROFILE: home,
    APPDATA: home,
    LOCALAPPDATA: home,
    XDG_STATE_HOME: home,
    XDG_CONFIG_HOME: home,
    XDG_CACHE_HOME: home,
    XDG_DATA_HOME: home,
    LOADWISE_AGENT: '0',
    LOADWISE_CRASH_REPORTS: '0',
  };
  // npm exec is npx's launcher. Never fetch a missing executable from the registry.
  return (args: string[], expected = 0, cwd = project): string => {
    const result = runNpm(['exec', '--offline', '--no', '--', 'loadwise', ...args], cwd, env);
    const label = ['npx', 'loadwise', ...args].join(' ');
    if (result.status !== expected) throw new Error(label + ' expected exit ' + expected + ': ' + describe(result));
    console.log('ok   ' + label);
    return result.stdout;
  };
}

async function main(argv: readonly string[]): Promise<number> {
  const started = performance.now();
  const { tarball: packagedFile, previousVersions } = parseSmokeArguments(argv);
  // The real path: Windows runners report an 8.3 short temp path, which the hook would not match with the payload.
  const root = fs.realpathSync.native(fs.mkdtempSync(path.join(os.tmpdir(), 'loadwise-pack-smoke-')));
  const project = path.join(root, 'project');
  fs.mkdirSync(project);
  try {
    let tarball = packagedFile ? path.resolve(packagedFile) : '';
    if (!packagedFile) {
      step('npm pack', () => {
        tarball = packTarball(root);
      });
    }
    process.env.LOADWISE_ENGINE_BINARY = resolveEngineBinary(
      { packageRoot, environment: process.env, cwd: process.cwd() },
      true,
    );
    step(`npm install ${path.basename(tarball)}`, () => createProject(project, tarball));
    const cli = path.join(project, 'node_modules', 'loadwise', 'dist', 'bin', 'loadwise.js');
    console.log('Installed bytes including optional dependencies:', installedBytes(path.join(project, 'node_modules')));
    step('installed package exports its metadata, examples and schemas', () => checkInstalledAssets(project));
    step('strict NodeNext consumer', () => checkInstalledTypes(project));
    step('npm exec loadwise --version', () => checkBinShim(project));
    step('strict default hides unproven rules', () => checkStrictDefaults(cli, project));
    step('showUnprovenRules shows the detector fixtures', () => enableUnprovenRules(project));
    step('loadwise check --json reports all five pillars', () => checkAllPillars(cli, project));
    step('installed package exposes the read-only Node scan', () => checkNodeScan(project));
    step('polyglot rule files are installed', () => checkPolyglotFiles(project));
    step('edit hook reports the edited files', () => checkEditHook(project));
    await checkInstalledCommands(project, installedCli(project), EXPECTED_CHECK_RULES);
    const minimal = path.join(root, 'minimal');
    fs.mkdirSync(minimal);
    step('install without optional dependencies', () => createProject(minimal, tarball, true));
    console.log('Installed bytes without optional dependencies:', installedBytes(path.join(minimal, 'node_modules')));
    enableUnprovenRules(minimal);
    step('Node scan works without optional dependencies', () => checkNodeScan(minimal));
    await runEnvironmentChecks({ root, tarball, project, minimal, fixtures: FIXTURES, runNpm, previousVersions });
    console.log(`Package smoke test passed in ${((performance.now() - started) / 1000).toFixed(1)} s.`);
    return 0;
  } catch (error) {
    console.error(`Package smoke test failed: ${error instanceof Error ? error.message : String(error)}`);
    return 1;
  } finally {
    fs.rmSync(root, { recursive: true, force: true, maxRetries: 5, retryDelay: 500 });
  }
}

if (process.argv[1] && path.resolve(process.argv[1]) === import.meta.filename)
  process.exitCode = await main(process.argv.slice(2));
