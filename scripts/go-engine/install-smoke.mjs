// Installs the packed loadwise and engine packages the way users do, with each package manager, and checks that the
// installed CLI runs the engine of this platform's package.
//
//   node scripts/go-engine/install-smoke.mjs --tarballs <folder> [--managers npm,pnpm,...] [--cases <name,...>]
//     [--work <folder>] [--keep]
//
// <folder> holds loadwise-<version>.tgz, packed with the engine pins (engine-pins.mjs --inject), and the engine
// packages it names. Nothing has to be published: a registry on 127.0.0.1 serves those tarballs under the packages'
// real names, with the exact optional dependencies a release has, and passes every other request to npm.
//
// Without --managers, the package managers found on this machine are tested. With it, a missing one fails the run.
// SMOKE_YARN_CLASSIC and SMOKE_YARN_BERRY name a yarn.js when `yarn` on PATH is not that major version. Every install,
// cache and global prefix is under one new folder in --work (the system temp folder by default).
import { spawn } from 'node:child_process';
import { createHash } from 'node:crypto';
import fs from 'node:fs';
import http from 'node:http';
import os from 'node:os';
import path from 'node:path';
import { pathToFileURL } from 'node:url';
import { packedManifest } from './engine-pins.mjs';
import { enginePackageName } from './platform-binary.mjs';

const publicRegistry = 'https://registry.npmjs.org';
const commandTimeout = 10 * 60 * 1000;
const executableBits = 0o111;
const failureOutputLength = 4000;
// Older than the minimum release age that pnpm and Yarn apply to new versions by default.
const publishedAt = '2020-01-01T00:00:00.000Z';
const engineStampFolder = 'engine-verified';
const platformKey = `${process.platform}-${process.arch}`;

// One finding of a rule that shows by default.
const findingRule = 'ts-suppression-without-reason';
const findingSource = `// @ts-ignore
export const total: number = 'none';
`;
// A clean file in another language makes the engine start ast-grep, which loadwise installs beside itself.
const pythonSource = 'def total(value):\n    return value\n';
const astGrepSkipped = 'the ast-grep binary is not installed';
const cleanSource = `export function checkedTotal(total: number): number {
  if (total < 0) throw new RangeError('negative total');
  return total;
}
`;
const fixtureTsconfig = { compilerOptions: { target: 'ES2022', strict: true, types: [] }, include: ['*.ts'] };

// The flag each manager has for leaving optional packages out. Yarn 2 and later has none.
const omitOptionalFlags = {
  npm: '--omit=optional',
  pnpm: '--no-optional',
  'yarn-classic': '--ignore-optional',
  bun: '--omit=optional',
};
const managerNames = ['npm', 'pnpm', 'yarn-classic', 'yarn-berry', 'bun'];

const cases = [
  { name: 'npm', manager: 'npm' },
  { name: 'npm-ignore-scripts', manager: 'npm', installArguments: ['--ignore-scripts'] },
  { name: 'npm-unusual-path', manager: 'npm', projectFolder: 'café projet 日本語 (x)' },
  { name: 'npm-read-only', manager: 'npm', readOnly: true },
  { name: 'npm-global', manager: 'npm', layout: 'global' },
  { name: 'npx', manager: 'npm', layout: 'npx' },
  { name: 'npm-omit-optional', manager: 'npm', expect: 'missing-engine' },
  { name: 'npm-wrong-version', manager: 'npm', expect: 'wrong-version' },
  { name: 'pnpm', manager: 'pnpm' },
  { name: 'pnpm-ignore-scripts', manager: 'pnpm', installArguments: ['--ignore-scripts'] },
  { name: 'pnpm-omit-optional', manager: 'pnpm', expect: 'missing-engine' },
  { name: 'yarn-classic', manager: 'yarn-classic' },
  { name: 'yarn-classic-omit-optional', manager: 'yarn-classic', expect: 'missing-engine' },
  { name: 'yarn-berry-node-modules', manager: 'yarn-berry', linker: 'node-modules' },
  { name: 'yarn-berry-pnp', manager: 'yarn-berry', linker: 'pnp' },
  { name: 'bun', manager: 'bun' },
  { name: 'bun-omit-optional', manager: 'bun', expect: 'missing-engine' },
];

function parseArguments(argv) {
  const options = { keep: false, work: os.tmpdir(), managers: undefined, cases: undefined, tarballs: undefined };
  for (let index = 0; index < argv.length; index++) {
    const flag = argv[index];
    if (flag === '--keep') {
      options.keep = true;
      continue;
    }
    const value = argv[++index];
    if (!['--tarballs', '--managers', '--cases', '--work'].includes(flag) || !value)
      throw new Error(
        'Usage: install-smoke.mjs --tarballs <folder> [--managers <list>] [--cases <list>] [--work <folder>] [--keep]',
      );
    const key = flag.slice(2);
    options[key] = key === 'managers' || key === 'cases' ? value.split(',') : path.resolve(value);
  }
  if (!options.tarballs) throw new Error('--tarballs <folder> is required.');
  for (const manager of options.managers ?? [])
    if (!managerNames.includes(manager))
      throw new Error(`Unknown manager ${manager}. Known: ${managerNames.join(', ')}`);
  for (const name of options.cases ?? [])
    if (!cases.some((testCase) => testCase.name === name)) throw new Error(`Unknown case ${name}.`);
  return options;
}

/** The registry document of one packed package, as `npm publish` would have produced it. */
function packument(manifest, tarball, tarballUrl) {
  const { name, version } = manifest;
  const dist = {
    tarball: tarballUrl,
    integrity: 'sha512-' + createHash('sha512').update(tarball).digest('base64'),
  };
  return {
    name,
    'dist-tags': { latest: version },
    versions: { [version]: { ...manifest, dist } },
    time: { created: publishedAt, modified: publishedAt, [version]: publishedAt },
  };
}

/** What is wrong with the output of a run that had to report the missing engine, or an empty list. */
function missingEngineProblems({ status, output }, manager) {
  return errorProblems({ status, output }, [
    `Loadwise needs the Go engine binary for ${platformKey}`,
    enginePackageName(process.platform, process.arch),
    omitOptionalFlags[manager],
  ]);
}

/** An indented `at <place>:<line>:<column>`, tested in parts so that no pattern backtracks over the output. */
function isStackFrame(line) {
  const frame = line.trimStart();
  return frame !== line && frame.startsWith('at ') && /:\d+:\d+\)?$/.test(frame);
}

/** An install error must exit 2 with its message and no stack trace. */
function errorProblems({ status, output }, expectedTexts) {
  const problems = [];
  if (status !== 2) problems.push(`exit code ${status}, expected 2`);
  for (const text of expectedTexts) if (!output.includes(text)) problems.push(`the output lacks "${text}"`);
  if (output.split(/\r?\n/).some(isStackFrame)) problems.push('the output has a stack trace');
  return problems;
}

/** Only Windows package manager shims need cmd. Pass their path arguments through one level of variable expansion. */
function run(command, { cwd, env }) {
  const shell = process.platform === 'win32' && !command[0].toLowerCase().endsWith('.exe');
  let [executable, ...args] = command;
  if (shell) {
    env = { ...env };
    executable = command
      .map((argument, index) => {
        // Quoting a bare command makes cmd resolve the shim's %~dp0 against cwd instead of its PATH entry.
        if (index === 0 && /^[a-z]+$/i.test(argument)) return argument;
        const key = `LOADWISE_SMOKE_ARG_${index}`;
        env[key] = argument;
        return `"%${key}%"`;
      })
      .join(' ');
    args = [];
  }
  return new Promise((resolve) => {
    const child = spawn(executable, args, { cwd, env, shell, windowsHide: true });
    // Not spawn's own `timeout`: when a program is missing, Node 22 leaves that timer running and the process waits for it.
    const timer = setTimeout(() => child.kill(), commandTimeout);
    const finish = (result) => {
      clearTimeout(timer);
      resolve(result);
    };
    let stdout = '';
    let stderr = '';
    child.stdout.setEncoding('utf8').on('data', (chunk) => (stdout += chunk));
    child.stderr.setEncoding('utf8').on('data', (chunk) => (stderr += chunk));
    child.on('error', (error) => finish({ status: null, stdout, stderr: stderr + error.message }));
    child.on('close', (status) => finish({ status, stdout, stderr }));
  });
}

async function runOrThrow(command, options) {
  const result = await run(command, options);
  if (result.status !== 0) throw new Error(describe(command, result));
  return result;
}

function describe(command, { status, stdout, stderr }) {
  return `${command.join(' ')} exited with ${status}\n${(stdout + stderr).slice(-failureOutputLength)}`;
}

function readTarballs(folder) {
  const packages = new Map();
  for (const file of fs.readdirSync(folder).filter((name) => name.endsWith('.tgz'))) {
    const tarball = path.join(folder, file);
    const manifest = packedManifest(tarball);
    packages.set(manifest.name, { file, manifest, contents: fs.readFileSync(tarball) });
  }
  const loadwise = packages.get('loadwise');
  if (!loadwise) throw new Error(`${folder} has no loadwise tarball.`);
  const engine = enginePackageName(process.platform, process.arch);
  if (!loadwise.manifest.optionalDependencies?.[engine] || !packages.has(engine))
    throw new Error(`${folder} needs the ${engine} tarball, and a loadwise tarball that names it (engine-pins.mjs).`);
  return packages;
}

async function passThrough(request, response) {
  const target = new URL(request.url, publicRegistry);
  // A request line may hold a whole address; only the public registry is asked.
  if (target.origin !== new URL(publicRegistry).origin) {
    response.writeHead(400).end();
    return;
  }
  const upstream = await fetch(target, {
    headers: { accept: request.headers.accept ?? 'application/json' },
  });
  response.writeHead(upstream.status, { 'content-type': upstream.headers.get('content-type') ?? 'application/json' });
  response.end(Buffer.from(await upstream.arrayBuffer()));
}

async function startRegistry(packages) {
  const tarballPath = '/-/local-tarballs/';
  const server = http.createServer((request, response) => {
    const requested = decodeURIComponent(request.url.slice(1));
    const local = packages.get(requested);
    if (local) {
      const url = `http://127.0.0.1:${server.address().port}${tarballPath}${local.file}`;
      response.writeHead(200, { 'content-type': 'application/json' });
      response.end(JSON.stringify(packument(local.manifest, local.contents, url)));
      return;
    }
    const tarball = [...packages.values()].find(({ file }) => request.url === tarballPath + file);
    if (tarball) {
      response.writeHead(200, { 'content-type': 'application/octet-stream' });
      response.end(tarball.contents);
      return;
    }
    if (request.method !== 'GET') {
      response.writeHead(404).end();
      return;
    }
    passThrough(request, response).catch((error) => response.writeHead(502).end(String(error)));
  });
  await new Promise((resolve) => server.listen(0, '127.0.0.1', resolve));
  return { url: `http://127.0.0.1:${server.address().port}/`, close: () => server.close() };
}

/** The environment of every command: no user configuration, and every cache under the run's own folder. */
function isolatedEnvironment(root, registryUrl) {
  const inherited = Object.entries(process.env).filter(
    ([name]) => !/^(npm_|yarn_|pnpm_|bun_|loadwise_)/i.test(name) && name !== 'INIT_CWD',
  );
  const userConfig = path.join(root, 'user-npmrc');
  fs.writeFileSync(userConfig, '');
  const cache = (name) => path.join(root, 'cache', name);
  return {
    ...Object.fromEntries(inherited),
    npm_config_registry: registryUrl,
    npm_config_userconfig: userConfig,
    npm_config_cache: cache('npm'),
    npm_config_audit: 'false',
    npm_config_fund: 'false',
    npm_config_update_notifier: 'false',
    npm_config_store_dir: cache('pnpm-store'),
    npm_config_cache_dir: cache('pnpm-cache'),
    npm_config_state_dir: cache('pnpm-state'),
    YARN_CACHE_FOLDER: cache('yarn-classic'),
    YARN_GLOBAL_FOLDER: cache('yarn-berry'),
    BUN_INSTALL_CACHE_DIR: cache('bun'),
    COREPACK_ENABLE_NETWORK: '0',
    COREPACK_ENABLE_DOWNLOAD_PROMPT: '0',
  };
}

/** The command of each package manager found on this machine. */
async function findManagers(root, env) {
  const versionOf = async (command) => {
    const result = await run([...command, '--version'], { cwd: root, env });
    return result.status === 0 ? result.stdout.trim() : undefined;
  };
  const found = new Map();
  for (const name of ['npm', 'pnpm', 'bun']) {
    const version = await versionOf([name]);
    if (version) found.set(name, { command: [name], version });
  }
  for (const [name, override, isWantedMajor] of [
    ['yarn-classic', process.env.SMOKE_YARN_CLASSIC, (major) => major === 1],
    ['yarn-berry', process.env.SMOKE_YARN_BERRY, (major) => major > 1],
  ]) {
    const command = override ? [process.execPath, path.resolve(override)] : ['yarn'];
    const version = await versionOf(command);
    if (version && isWantedMajor(Number.parseInt(version, 10))) found.set(name, { command, version });
  }
  return found;
}

function writeJson(file, value) {
  fs.writeFileSync(file, JSON.stringify(value, null, 2) + '\n');
}

function writeSources(folder, source) {
  fs.mkdirSync(folder, { recursive: true });
  writeJson(path.join(folder, 'tsconfig.json'), fixtureTsconfig);
  fs.writeFileSync(path.join(folder, 'source.ts'), source);
}

/** A new project with one known finding, depending on the packed loadwise. */
function writeProject(folder, context) {
  const { testCase, version, registryUrl } = context;
  writeSources(folder, findingSource);
  fs.writeFileSync(path.join(folder, 'source.py'), pythonSource);
  const dependencies = testCase.layout ? {} : { loadwise: version };
  writeJson(path.join(folder, 'package.json'), { name: 'smoke', version: '1.0.0', private: true, dependencies });
  fs.writeFileSync(path.join(folder, '.npmrc'), `registry=${registryUrl}\n`);
  if (testCase.manager === 'yarn-berry') {
    // Without its own lockfile, Yarn takes a package.json above the project as the workspace root.
    fs.writeFileSync(path.join(folder, 'yarn.lock'), '');
    const settings = [
      `nodeLinker: ${testCase.linker}`,
      `npmRegistryServer: '${registryUrl}'`,
      "unsafeHttpWhitelist: ['127.0.0.1']",
      'enableImmutableInstalls: false',
      'enableTelemetry: false',
    ];
    fs.writeFileSync(path.join(folder, '.yarnrc.yml'), settings.join('\n') + '\n');
  }
}

/** Installs as the case says and returns the command that starts the installed loadwise. */
async function install(folder, context) {
  const { testCase, manager, env, version, caseRoot } = context;
  const extra = [...(testCase.installArguments ?? [])];
  if (testCase.expect === 'missing-engine') extra.push(omitOptionalFlags[testCase.manager]);
  if (testCase.layout === 'npx') return ['npx', '--yes', `--package=loadwise@${version}`, '--', 'loadwise'];
  if (testCase.layout === 'global') {
    const prefix = path.join(caseRoot, 'global prefix');
    await runOrThrow([...manager.command, 'install', '--global', `--prefix=${prefix}`, `loadwise@${version}`], {
      cwd: folder,
      env,
    });
    return [process.platform === 'win32' ? path.join(prefix, 'loadwise.cmd') : path.join(prefix, 'bin', 'loadwise')];
  }
  await runOrThrow([...manager.command, 'install', ...extra], { cwd: folder, env });
  if (testCase.manager === 'yarn-classic') return [...manager.command, '--silent', 'loadwise'];
  if (testCase.manager === 'yarn-berry') return [...manager.command, 'loadwise'];
  const shim = path.join(folder, 'node_modules', '.bin', 'loadwise');
  if (process.platform !== 'win32') return [shim];
  return [testCase.manager === 'bun' ? `${shim}.exe` : `${shim}.cmd`];
}

/** The engine binary the CLI verified against its pin, from the stamps it left in the case's cache folder. */
function verifiedEngine(cacheRoot) {
  const folder = path.join(cacheRoot, engineStampFolder);
  const stamps = fs.existsSync(folder) ? fs.readdirSync(folder) : [];
  const binaries = stamps.map((file) => JSON.parse(fs.readFileSync(path.join(folder, file), 'utf8')).binary);
  return binaries.length === 1 ? binaries[0] : undefined;
}

/** Throws unless the CLI used the binary of this platform's package, installed for this case. */
function checkVerifiedEngine(cacheRoot, root) {
  const binary = verifiedEngine(cacheRoot);
  if (!binary) throw new Error('The CLI verified no installed engine package.');
  const realBinary = fs.realpathSync(binary);
  const packageFolderName = `engine-${platformKey}`;
  if (!realBinary.includes(packageFolderName))
    throw new Error(`The engine ${realBinary} is not in ${packageFolderName}.`);
  const fromRun = path.relative(fs.realpathSync(root), realBinary);
  if (fromRun.startsWith('..') || path.isAbsolute(fromRun))
    throw new Error(`The engine ${realBinary} is not from this run's installs.`);
  if (process.platform !== 'win32' && (fs.statSync(realBinary).mode & executableBits) === 0)
    throw new Error(`The engine ${realBinary} is not executable.`);
}

/**
 * Yarn Plug'n'Play keeps packages in zip archives, from which a binary cannot start. It unpacks ast-grep's platform
 * package by itself only for the .exe it holds on Windows. Elsewhere the engine says it skipped ast-grep.
 */
function astGrepStaysZipped({ linker }, platform = process.platform) {
  return linker === 'pnp' && platform !== 'win32';
}

function findingCount(stdout) {
  return stdout.split(`"${findingRule}"`).length - 1;
}

async function checkWorkingInstall(command, folder, context) {
  const { env, version, root, cacheRoot } = context;
  const options = { cwd: folder, env };
  const reported = await runOrThrow([...command, '--version'], options);
  if (reported.stdout.trim() !== version) throw new Error(`--version printed ${reported.stdout.trim()}.`);

  const scan = [...command, 'check', '--json', '--fail-on', 'all'];
  const result = await run(scan, options);
  if (result.status !== 1 || findingCount(result.stdout) === 0)
    throw new Error(`Expected exit 1 and ${findingRule}.\n` + describe(scan, result));
  if (result.stderr.includes(astGrepSkipped) && !astGrepStaysZipped(context.testCase))
    throw new Error(`The engine did not find the installed ast-grep.\n` + describe(scan, result));
  checkVerifiedEngine(cacheRoot, root);

  const usage = await run([...command, 'check', '--no-such-option'], options);
  if (usage.status !== 2) throw new Error(describe(['check --no-such-option, expected 2,'], usage));
  fs.writeFileSync(path.join(folder, 'source.ts'), cleanSource);
  await runOrThrow([...command, 'check', '--fail-on', 'all'], options);
}

async function checkMissingEngine(command, folder, context) {
  const result = await run([...command, 'check'], { cwd: folder, env: context.env });
  const output = result.stdout + result.stderr;
  const problems = missingEngineProblems({ status: result.status, output }, context.testCase.manager);
  if (problems.length > 0) throw new Error(`${problems.join('; ')}\n${output.slice(-failureOutputLength)}`);
}

async function checkWrongVersion(command, folder, context) {
  const engine = enginePackageName(process.platform, process.arch);
  const manifestFile = path.join(folder, 'node_modules', ...engine.split('/'), 'package.json');
  const manifest = JSON.parse(fs.readFileSync(manifestFile, 'utf8'));
  writeJson(manifestFile, { ...manifest, version: '0.0.0' });
  const result = await run([...command, 'check'], { cwd: folder, env: context.env });
  const output = result.stdout + result.stderr;
  const problems = errorProblems({ status: result.status, output }, [
    `${engine} 0.0.0 is installed`,
    `needs exactly ${context.version}`,
  ]);
  if (problems.length > 0) throw new Error(`${problems.join('; ')}\n${output.slice(-failureOutputLength)}`);
}

function setReadOnly(folder, readOnly) {
  for (const entry of fs.readdirSync(folder, { recursive: true, withFileTypes: true })) {
    if (entry.isSymbolicLink()) continue;
    const file = path.join(entry.parentPath, entry.name);
    const { mode } = fs.statSync(file);
    fs.chmodSync(file, readOnly ? mode & ~0o222 : mode | 0o200);
  }
}

const expectations = {
  'missing-engine': checkMissingEngine,
  'wrong-version': checkWrongVersion,
  works: checkWorkingInstall,
};

async function runCase(testCase, { root, registryUrl, version, managers }) {
  const caseRoot = path.join(root, 'cases', testCase.name);
  const folder = path.join(caseRoot, testCase.projectFolder ?? 'project');
  const cacheRoot = path.join(caseRoot, 'loadwise-cache');
  const env = { ...isolatedEnvironment(root, registryUrl), LOADWISE_SCAN_CACHE_ROOT: cacheRoot };
  const context = {
    testCase,
    manager: managers.get(testCase.manager),
    env,
    version,
    registryUrl,
    root,
    caseRoot,
    cacheRoot,
  };
  writeProject(folder, context);
  const command = await install(folder, context);
  const installed = path.join(folder, 'node_modules');
  if (testCase.readOnly) setReadOnly(installed, true);
  try {
    await expectations[testCase.expect ?? 'works'](command, folder, context);
  } finally {
    if (testCase.readOnly) setReadOnly(installed, false);
  }
}

async function main(argv) {
  const options = parseArguments(argv);
  const packages = readTarballs(options.tarballs);
  const { version } = packages.get('loadwise').manifest;
  fs.mkdirSync(options.work, { recursive: true });
  const root = fs.mkdtempSync(path.join(options.work, 'loadwise-install-smoke-'));
  const registry = await startRegistry(packages);
  const results = [];
  try {
    const managers = await findManagers(root, isolatedEnvironment(root, registry.url));
    for (const name of options.managers ?? [])
      if (!managers.has(name)) results.push({ name, status: 'FAIL', detail: `${name} is not on this machine.` });
    for (const [name, { version: managerVersion }] of managers) console.log(`${name} ${managerVersion}`);
    const selected = cases.filter(
      ({ name, manager }) => (options.managers?.includes(manager) ?? true) && (options.cases?.includes(name) ?? true),
    );
    for (const testCase of selected) {
      if (!managers.has(testCase.manager)) {
        results.push({ name: testCase.name, status: 'skip', detail: `no ${testCase.manager}` });
        continue;
      }
      try {
        await runCase(testCase, { root, registryUrl: registry.url, version, managers });
        results.push({ name: testCase.name, status: 'pass' });
      } catch (error) {
        results.push({ name: testCase.name, status: 'FAIL', detail: error.message });
      }
      console.log(`${results.at(-1).status} ${testCase.name}`);
    }
  } finally {
    registry.close();
    if (!options.keep) fs.rmSync(root, { recursive: true, force: true, maxRetries: 3 });
  }
  console.log(`\nloadwise ${version} on ${platformKey}, Node ${process.version}`);
  for (const { name, status, detail } of results) console.log(`${status}  ${name}${detail ? `: ${detail}` : ''}`);
  if (results.some(({ status }) => status === 'FAIL') || !results.some(({ status }) => status === 'pass'))
    process.exitCode = 1;
}

export { astGrepStaysZipped, cases, errorProblems, missingEngineProblems, packument, parseArguments, run };

if (process.argv[1] && import.meta.url === pathToFileURL(process.argv[1]).href) {
  main(process.argv.slice(2)).catch((error) => {
    console.error(`Error: ${error instanceof Error ? error.message : String(error)}`);
    process.exitCode = 1;
  });
}
