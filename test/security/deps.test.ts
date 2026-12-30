import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import { pathToFileURL } from 'node:url';
import fs from 'node:fs';
import path from 'node:path';
import { test } from 'node:test';
import { scanDependencies } from '../../lib/security/deps/scan.js';
import { applyBaselineOptions } from '../../lib/shared/reporting/baseline.js';
import { assignFindingIds } from '../../lib/shared/reporting/declared-finding-ids.js';
import { findLockfile, createManifestLocator, readLockfilePackages } from '../../lib/security/deps/lockfiles.js';
import { cvssScore } from '../../lib/security/deps/cvss-score.js';
import { main as depsMain } from '../../lib/security/deps/cli.js';
import { findVulnerabilities } from '../../lib/security/deps/osv.js';
import { asResponse } from '../types/osv-fake.js';
import type { TestContext } from 'node:test';
import type { OsvRecord, VulnerabilityLookupOptions } from '../../lib/security/types/osv-vulnerability.js';
import type { Finding } from '../../lib/shared/types.js';
import type { FakeOsvCall } from '../types/osv-fake.js';
import { tempDirectory, tempProject } from '../shared/temp-project.js';
import { withReviewFirstOptIn } from '../shared/show-review-first.js';

const bin = path.resolve(import.meta.dirname, '../../bin/loadwise.js');
const dayMs = 24 * 60 * 60 * 1000;
const manifest = JSON.stringify(
  { name: 'app', dependencies: { alpha: '^1.0.0' }, devDependencies: { beta: '^2.0.0' } },
  null,
  2,
);

const npmLock = JSON.stringify(
  {
    lockfileVersion: 3,
    packages: {
      '': { name: 'app', dependencies: { alpha: '^1.0.0' }, devDependencies: { beta: '^2.0.0' } },
      'node_modules/alpha': { version: '1.0.0' },
      'node_modules/beta': { version: '2.0.0', dev: true },
      'node_modules/alpha/node_modules/@scope/gamma': { version: '3.0.0' },
      'node_modules/linked': { link: true, resolved: 'packages/linked' },
    },
  },
  null,
  2,
);

const pnpmV9Lock = `lockfileVersion: '9.0'

importers:

  .:
    dependencies:
      alpha:
        specifier: ^1.0.0
        version: 1.0.0
    devDependencies:
      beta:
        specifier: ^2.0.0
        version: 2.0.0(peer@1.0.0)

packages:

  '@scope/gamma@3.0.0':
    resolution: {integrity: sha512-aaa}

  alpha@1.0.0:
    resolution: {integrity: sha512-bbb}

  beta@2.0.0:
    resolution: {integrity: sha512-ccc}

  devtool@4.0.0:
    resolution: {integrity: sha512-ddd}

snapshots:

  '@scope/gamma@3.0.0': {}

  alpha@1.0.0:
    dependencies:
      '@scope/gamma': 3.0.0

  beta@2.0.0(peer@1.0.0):
    dependencies:
      devtool: 4.0.0

  devtool@4.0.0: {}
`;

const pnpmV6Lock = `lockfileVersion: '6.0'

dependencies:
  alpha:
    specifier: ^1.0.0
    version: 1.0.0

devDependencies:
  beta:
    specifier: ^2.0.0
    version: 2.0.0

packages:

  /alpha@1.0.0:
    resolution: {integrity: sha512-bbb}
    dev: false

  /beta@2.0.0:
    resolution: {integrity: sha512-ccc}
    dev: true
`;

const yarnV1Lock = `# yarn lockfile v1


alpha@^1.0.0, alpha@^1.1.0:
  version "1.2.0"
  resolved "https://registry.yarnpkg.com/alpha/-/alpha-1.2.0.tgz#abc"

"@scope/gamma@^3.0.0":
  version "3.0.0"

beta@^2.0.0:
  version "2.0.0"
`;

const yarnBerryLock = `__metadata:
  version: 8

"alpha@npm:^1.0.0":
  version: 1.2.0
  resolution: "alpha@npm:1.2.0"

"app@workspace:.":
  version: 0.0.0-use.local
  resolution: "app@workspace:."

"@scope/gamma@npm:^3.0.0":
  version: 3.0.0

"beta@npm:^2.0.0":
  version: 2.0.0
`;

// Dependency advisories are hidden by default until evidence admits the rule; these fixtures opt in to see them.
function project(context: TestContext, files: Record<string, string>) {
  return tempProject(context, withReviewFirstOptIn({ 'package.json': manifest, ...files }), {
    prefix: 'loadwise-deps-',
  });
}

// The finding of a dependency scan for one package; `package` is detail the scan attaches to its
// findings.
function findingOfPackage(findings: readonly Finding[], packageName: string): Finding {
  const found = findings.find(({ package: scanned }) => {
    return typeof scanned === 'object' && scanned !== null && 'name' in scanned && scanned.name === packageName;
  });
  assert.ok(found, `no finding for ${packageName}`);
  return found;
}

function packagesOf(root: string) {
  const location = findLockfile(root);
  assert.ok(location);
  const packages = readLockfilePackages(location);
  return Object.fromEntries(packages.map((entry) => [`${entry.name}@${entry.version}`, entry]));
}

function vulnerability(id: string, overrides: Partial<OsvRecord> = {}): OsvRecord {
  return {
    id,
    aliases: [],
    summary: `Summary of ${id}`,
    database_specific: { severity: 'HIGH' },
    affected: [
      {
        package: { ecosystem: 'npm', name: 'alpha' },
        ranges: [{ type: 'SEMVER', events: [{ introduced: '0' }, { fixed: '1.0.5' }] }],
      },
    ],
    ...overrides,
  };
}

// Answers OSV requests from `vulnerabilitiesByPackage` ("name@version" -> records) and records
// every call.
function fakeOsv(vulnerabilitiesByPackage: Record<string, OsvRecord[]>) {
  const calls: FakeOsvCall[] = [];
  const byId = new Map(
    Object.values(vulnerabilitiesByPackage)
      .flat()
      .map((record): [string, OsvRecord] => [record.id, record]),
  );
  async function fetchImpl(input: string | URL | Request, init: RequestInit = {}): Promise<Response> {
    const url = String(input);
    const call: FakeOsvCall = { url, body: init.body ? JSON.parse(String(init.body)) : undefined };
    calls.push(call);
    assert.ok(init.signal, 'every request carries a timeout signal');
    if (url.endsWith('/v1/querybatch')) {
      assert.ok(call.body);
      const results = call.body.queries.map(({ package: { name }, version }) => ({
        vulns: (vulnerabilitiesByPackage[`${name}@${version}`] ?? []).map(({ id }) => ({ id })),
      }));
      return asResponse({ ok: true, status: 200, json: async () => ({ results }) });
    }
    const record = byId.get(decodeURIComponent(url.split('/v1/vulns/')[1]));
    return asResponse({ ok: Boolean(record), status: record ? 200 : 404, json: async () => record });
  }
  return { fetchImpl, calls };
}

function isolateEnvironment(context: TestContext, ...keys: string[]): NodeJS.ProcessEnv {
  const previous = process.env;
  const environment = { ...previous };
  for (const key of keys) delete environment[key];
  process.env = environment;
  context.after(() => {
    process.env = previous;
  });
  return environment;
}

function cacheDirectory(context: TestContext) {
  return tempDirectory(context, 'loadwise-deps-cache-');
}

function scanOptionsFor(
  context: TestContext,
  vulnerabilitiesByPackage: Record<string, OsvRecord[]>,
): VulnerabilityLookupOptions {
  return { fetchImpl: fakeOsv(vulnerabilitiesByPackage).fetchImpl, cacheDirectory: cacheDirectory(context) };
}

// Runs `loadwise sec` with `fetch` answered from `vulnerabilitiesByPackage` and an empty advisory cache. The preload is
// a Node option, which the lookup process the CLI starts under --online inherits.
function spawnSec(context: TestContext, args: string[], vulnerabilitiesByPackage: Record<string, OsvRecord[]> = {}) {
  const preload = path.join(tempDirectory(context, 'loadwise-deps-preload-'), 'osv.mjs');
  fs.writeFileSync(
    preload,
    `const records = ${JSON.stringify(vulnerabilitiesByPackage)};
globalThis.fetch = async (input, init) => {
  const url = String(input);
  if (!url.endsWith('/v1/querybatch')) {
    const id = decodeURIComponent(url.split('/v1/vulns/')[1]);
    const record = Object.values(records).flat().find((candidate) => candidate.id === id);
    return new Response(JSON.stringify(record ?? {}), { status: record ? 200 : 404 });
  }
  const results = JSON.parse(init.body).queries.map(({ package: { name }, version }) => ({
    vulns: (records[name + '@' + version] ?? []).map(({ id }) => ({ id })),
  }));
  return new Response(JSON.stringify({ results }));
};
`,
  );
  const cache = cacheDirectory(context);
  return spawnSync(process.execPath, ['--import', pathToFileURL(preload).href, bin, 'sec', ...args], {
    encoding: 'utf8',
    windowsHide: true,
    env: { ...process.env, HOME: cache, LOCALAPPDATA: cache, XDG_CACHE_HOME: cache },
  });
}

async function captured(run: () => Promise<number>) {
  const lines: string[] = [];
  const original = console.log;
  console.log = (line: string) => lines.push(line);
  try {
    return { code: await run(), lines };
  } finally {
    console.log = original;
  }
}

test('package-lock.json v3 gives direct, dev and nested packages with their lockfile lines', (context) => {
  const packages = packagesOf(project(context, { 'package-lock.json': npmLock }));
  assert.deepEqual(Object.keys(packages), ['alpha@1.0.0', 'beta@2.0.0', '@scope/gamma@3.0.0']);
  assert.equal(packages['alpha@1.0.0'].direct, true);
  assert.equal(packages['beta@2.0.0'].dev, true);
  assert.equal(packages['@scope/gamma@3.0.0'].direct, false);
  const gammaLine = npmLock.split('\n')[packages['@scope/gamma@3.0.0'].line - 1];
  assert.equal(gammaLine.trim(), '"node_modules/alpha/node_modules/@scope/gamma": {');
});

test('npm resolves workspace declarations to local and hoisted packages', async (context) => {
  const workspaceManifest = { name: 'app', dependencies: { alpha: '^2', shared: '^1' } };
  const text = JSON.stringify(
    {
      lockfileVersion: 3,
      packages: {
        '': { dependencies: { alpha: '^1' } },
        'packages/app': workspaceManifest,
        'node_modules/app': { link: true, resolved: 'packages/app' },
        'node_modules/alpha': { version: '1.0.0' },
        'packages/app/node_modules/alpha': { version: '2.0.0' },
        'node_modules/shared': { version: '1.0.0' },
      },
    },
    null,
    2,
  );
  const root = project(context, {
    'package-lock.json': text,
    'packages/app/package.json': JSON.stringify(workspaceManifest, null, 2),
  });
  const packages = packagesOf(root);
  assert.deepEqual(Object.keys(packages).sort(), ['alpha@1.0.0', 'alpha@2.0.0', 'shared@1.0.0']);
  for (const key of ['alpha@2.0.0', 'shared@1.0.0'])
    assert.deepEqual(packages[key].declarations, [
      { directory: path.join(root, 'packages/app'), name: packages[key].name },
    ]);
  assert.match(text.split('\n')[packages['alpha@2.0.0'].line - 1], /packages\/app\/node_modules\/alpha/);
  const options = scanOptionsFor(context, {
    'alpha@2.0.0': [
      vulnerability('GHSA-workspace', {
        affected: [
          {
            package: { ecosystem: 'npm', name: 'alpha' },
            ranges: [{ type: 'SEMVER', events: [{ introduced: '0' }, { fixed: '2.0.1' }] }],
          },
        ],
      }),
    ],
  });
  const { findings } = await scanDependencies(root, options);
  assert.equal(findings.length, 1);
  assert.equal(findings[0].file, path.join(root, 'packages/app/package.json'));
  assert.equal(findings[0].line, 4);
  assert.equal(findings[0].ruleId, 'dependency-known-vulnerability');
  assert.match(findings[0].message, /Declaring project directories: packages\/app/);
  assert.doesNotMatch(findings[0].message, /npm install/);
  assert.equal(findings[0].contextualReason, undefined);
});

test('npm shrinkwrap has precedence, including when its format is unsupported', (context) => {
  const shrinkwrap = npmLock.replace('"version": "1.0.0"', '"version": "1.1.0"');
  const layouts: Record<string, string>[] = [{}, { 'package-lock.json': npmLock }];
  for (const files of layouts) {
    const root = project(context, { ...files, 'npm-shrinkwrap.json': shrinkwrap });
    const lockfile = findLockfile(root);
    assert.ok(lockfile);
    assert.equal(path.basename(lockfile.filename), 'npm-shrinkwrap.json');
    assert.ok(packagesOf(root)['alpha@1.1.0']);
    assert.equal(packagesOf(root)['alpha@1.0.0'], undefined);
  }
  const root = project(context, { 'package-lock.json': npmLock, 'npm-shrinkwrap.json': '{"lockfileVersion":1}' });
  assert.throws(() => packagesOf(root), /npm-shrinkwrap\.json lockfileVersion 1/);
});

test('Cargo.lock sends exact crates.io identities independently of same-named npm pins', async (context) => {
  const root = project(context, {
    'Cargo.lock': `# This file is automatically @generated by Cargo.
version = 4

[[package]]
name = "fixture-app"
version = "1.0.0"
dependencies = [
 "fixture-leaf",
]

[[package]] # registry dependency
name = "fixture-leaf"
version = "1.0.0"
source = "registry+https://github.com/rust-lang/crates.io-index"
checksum = "8f6e8f8f2118938465b10baed5b476e1cb0b183bd849c944358af33127c18df2"

[[package]]
name = "fixture-replaced"
version = "1.0.0"
source = "registry+https://github.com/rust-lang/crates.io-index"
replace = "fixture-replaced 1.0.0"

[[package]]
name = "fixture-patched"
version = "1.0.0"
source = "git+https://example.test/fixture-patched#0123456789"

[[package]]
name = "fixture-private"
version = "1.0.0"
source = "registry+https://example.test/index"
`,
  });
  const warnings = context.mock.method(console, 'error', () => {});
  const queries: unknown[] = [];
  const options: VulnerabilityLookupOptions = {
    cacheDirectory: cacheDirectory(context),
    fetchImpl: async (input, init) => {
      if (String(input).endsWith('/querybatch')) {
        const { queries: requested } = JSON.parse(String(init?.body));
        queries.push(...requested);
        return Response.json({
          results: requested.map((query: { package: { ecosystem: string } }) =>
            query.package.ecosystem === 'crates.io' ? { vulns: [{ id: 'LOCAL-CARGO' }] } : {},
          ),
        });
      }
      return Response.json({
        id: 'LOCAL-CARGO',
        affected: [
          {
            package: { ecosystem: 'npm', name: 'fixture-leaf' },
            ranges: [{ type: 'SEMVER', events: [{ introduced: '0' }, { fixed: '1.0.1' }] }],
          },
        ],
      });
    },
  };
  assert.equal((await findVulnerabilities([{ name: 'fixture-leaf', version: '1.0.0' }], options)).size, 0);
  const { findings, scannedPackages, dependencyCoverage } = await scanDependencies(root, options);
  assert.equal(scannedPackages, 1);
  // The source-less root crate is local; the replaced, git and private-registry crates are skipped.
  assert.equal(dependencyCoverage.skippedIdentities, 3);
  assert.deepEqual(queries, [
    { package: { name: 'fixture-leaf', ecosystem: 'npm' }, version: '1.0.0' },
    { package: { name: 'fixture-leaf', ecosystem: 'crates.io' }, version: '1.0.0' },
  ]);
  assert.equal(findings.length, 1);
  assert.match(findings[0].message, /production reachability is unknown/i);
  assert.equal(findings[0].fixedVersion, undefined);
  assert.ok(findings[0].package && typeof findings[0].package === 'object');
  assert.equal(Reflect.get(findings[0].package, 'ecosystem'), 'crates.io');
  assert.match(
    warnings.mock.calls
      .map(({ arguments: args }) => args)
      .flat()
      .join(' '),
    /3 unqueried/,
  );
  fs.writeFileSync(path.join(root, 'Cargo.lock'), 'version = 20');
  await assert.rejects(scanDependencies(root, options), /Cargo\.lock version 20 is not supported/);
});

test('Deno lock v5 queries public npm pins and reports skipped identities', async (context) => {
  const lock = JSON.stringify(
    {
      version: '5',
      specifiers: { 'npm:is-number@7.0.0': '7.0.0', 'npm:@types/node@22.1.0': '22.1.0' },
      npm: {
        'is-number@7.0.0': {
          integrity: 'sha512-benign-value',
          tarball: 'https://registry.npmjs.org/is-number/-/is-number-7.0.0.tgz',
        },
        '@types/node@22.1.0': { dependencies: ['undici-types'], integrity: 'sha512-benign-value' },
        'undici-types@6.13.0': { integrity: 'sha512-benign-value' },
        'example-peer@1.0.0_example@2.0.0': { integrity: 'sha512-benign-value' },
        'internal@1.0.0': {
          integrity: 'sha512-benign-value',
          tarball: 'https://registry.example.test/internal/-/internal-1.0.0.tgz',
        },
      },
      jsr: { '@example/mod@1.0.0': { integrity: 'benign-value' } },
      remote: { 'https://example.test/mod.ts': 'benign-value' },
    },
    null,
    2,
  );
  const root = project(context, { 'deno.lock': lock });
  const warnings = context.mock.method(console, 'error', () => {});
  const queries: unknown[] = [];
  const result = await scanDependencies(root, {
    cacheDirectory: cacheDirectory(context),
    fetchImpl: async (input, init) => {
      if (String(input).endsWith('/querybatch')) {
        assert.equal(typeof init?.body, 'string');
        const body = JSON.parse(String(init?.body));
        queries.push(...body.queries);
        return Response.json({ results: [{ vulns: [{ id: 'LOCAL-DENO' }] }, {}, {}, {}] });
      }
      return Response.json({ id: 'LOCAL-DENO' });
    },
  });
  assert.deepEqual(queries, [
    { package: { name: 'is-number', ecosystem: 'npm' }, version: '7.0.0' },
    { package: { name: '@types/node', ecosystem: 'npm' }, version: '22.1.0' },
    { package: { name: 'undici-types', ecosystem: 'npm' }, version: '6.13.0' },
    { package: { name: 'example-peer', ecosystem: 'npm' }, version: '1.0.0' },
  ]);
  assert.match(result.findings[0].message, /production reachability is unknown/i);
  assert.equal(result.findings[0].contextualReason, undefined);
  assert.match(
    warnings.mock.calls
      .map(({ arguments: args }) => args)
      .flat()
      .join(' '),
    /1 JSR.*1 URL.*1 non-public-registry or unresolved npm identities/,
  );
  fs.writeFileSync(path.join(root, 'deno.lock'), lock.replace('"version": "5"', '"version": "9"'));
  await assert.rejects(scanDependencies(root), /deno\.lock version 9 is not supported/);
});

test('Deno skips tarball-less npm pins under a configured registry and retains public tarballs', async (context) => {
  const environment = isolateEnvironment(context, 'NPM_CONFIG_REGISTRY', 'npm_config_registry');
  const lock = JSON.stringify({
    version: '5',
    npm: {
      '@example/internal@1.0.0': { integrity: 'sha512-benign-value' },
      'is-number@7.0.0': {
        integrity: 'sha512-benign-value',
        tarball: 'https://registry.npmjs.org/is-number/-/is-number-7.0.0.tgz',
      },
    },
  });
  const scope = project(context, {
    '.npmrc': '@example:registry=https://packages.example.test/\n',
    'deno.lock': lock,
  });
  const environmentFixture = project(context, { 'deno.lock': lock });
  for (const root of [scope, environmentFixture]) {
    if (root === environmentFixture) environment.NPM_CONFIG_REGISTRY = 'https://packages.example.test/';
    const { fetchImpl, calls } = fakeOsv({});
    const report = await scanDependencies(root, { fetchImpl, cacheDirectory: cacheDirectory(context) });
    assert.equal(report.dependencyCoverage.skippedIdentities, 1);
    assert.deepEqual(calls[0].body?.queries, [{ package: { name: 'is-number', ecosystem: 'npm' }, version: '7.0.0' }]);
  }
});

test('nearer new lockfiles keep the ancestor npm advisory inventory', async (context) => {
  const warnings = context.mock.method(console, 'error', () => {});
  const root = project(context, {
    'package-lock.json': npmLock,
    'packages/deno/deno.lock': '{ "version": "5", "npm": { "unrelated@1.0.0": {} } }',
    'packages/bun/bun.lockb': 'unsupported fixture',
    'packages/cargo/Cargo.lock': 'version = 4\n',
  });
  for (const name of ['deno', 'bun', 'cargo']) {
    const directory = path.join(root, 'packages', name);
    const { fetchImpl } = fakeOsv({ 'alpha@1.0.0': [vulnerability('LOCAL-PARENT')] });
    const report = await scanDependencies(directory, { fetchImpl, cacheDirectory: cacheDirectory(context) });
    assert.equal(report.dependencyCoverage.lockfile, path.join(root, 'package-lock.json'));
    assert.match(findingOfPackage(report.findings, 'alpha').message, /LOCAL-PARENT/);
    assert.ok(warnings.mock.calls.some(({ arguments: [message] }) => String(message).includes(directory)));
  }
});

for (const version of [0, 1, 2, 3]) {
  test(`Bun text lock version ${version} retains public registry identity for npm aliases`, async (context) => {
    const lock = `{
    "lockfileVersion": ${version},
    "configVersion": 1,
    "workspaces": {
      "": { "name": "bun-lock-fixture", "dependencies": { "num-check": "npm:is-number@7.0.0", }, },
    },
    ${version === 3 ? '"overrides": { "is-number@7": { ".": "7.0.0" } },' : ''}
    "packages": {
      // The alias lives in the key. The resolution identifies the registry package.
      "num-check": ["is-number@7.0.0", "", {}, "sha512-benign-value"],
      "local": ["local@workspace:packages/local"],
      "internal": ["internal@1.0.0", "https://registry.example.test/internal.tgz", {}, "sha512-benign-value"],
      "@types/node": ["@types/node@22.1.0", "", {}, "sha512-benign-value"],
    },
  }`;
    const root = project(context, { 'bun.lock': lock });
    const { fetchImpl, calls } = fakeOsv({ 'is-number@7.0.0': [vulnerability('LOCAL-BUN')] });
    const { findings, scannedPackages, dependencyCoverage } = await scanDependencies(root, {
      fetchImpl,
      cacheDirectory: cacheDirectory(context),
    });
    assert.equal(scannedPackages, 2);
    // Only the private registry package is skipped; the workspace package is local.
    assert.equal(dependencyCoverage.skippedIdentities, 1);
    assert.deepEqual(calls[0].body?.queries, [
      { package: { name: 'is-number', ecosystem: 'npm' }, version: '7.0.0' },
      { package: { name: '@types/node', ecosystem: 'npm' }, version: '22.1.0' },
    ]);
    assert.equal(findings.length, 1);
    assert.match(findings[0].message, /is-number@7\.0\.0.*production reachability is unknown/i);
    assert.equal(findings[0].contextualReason, undefined);
    assert.match(lock.split('\n')[findings[0].line - 1], /"num-check"/);
  });
}

test('Bun with a lowercase registry override skips packages of unknown provenance', (context) => {
  const environment = isolateEnvironment(context, 'NPM_CONFIG_REGISTRY', 'npm_config_registry');
  environment.npm_config_registry = 'https://registry.example.test/';
  const lock = { lockfileVersion: 3, packages: { internal: ['internal@1.0.0', '', {}, 'sha512-benign-value'] } };
  assert.deepEqual(Object.keys(packagesOf(project(context, { 'bun.lock': JSON.stringify(lock) }))), []);
});

test('Bun skips empty registry entries when the project configures a scoped registry', async (context) => {
  const root = project(context, {
    'bunfig.toml': '[install.scopes]\nexample = "https://registry.example.test/"\n',
    'bun.lock': JSON.stringify({
      lockfileVersion: 3,
      packages: {
        '@example/library': ['@example/library@1.0.0', '', {}, 'sha512-benign-value'],
        'is-number': ['is-number@7.0.0', 'https://registry.npmjs.org/', {}, 'sha512-benign-value'],
      },
    }),
  });
  const { fetchImpl, calls } = fakeOsv({});
  const result = await captured(() =>
    depsMain(['--online', '--json', root], { fetchImpl, cacheDirectory: cacheDirectory(context) }),
  );
  assert.equal(result.code, 0);
  const report = JSON.parse(result.lines[0]);
  assert.equal(report.scannedPackages, 1);
  assert.deepEqual(report.dependencyCoverage, {
    manager: 'bun',
    lockfile: path.join(root, 'bun.lock'),
    skippedIdentities: 1,
  });
  assert.deepEqual(calls[0].body?.queries, [{ package: { name: 'is-number', ecosystem: 'npm' }, version: '7.0.0' }]);
});

test('a wholly unchecked advisory inventory exits 2 without querying OSV', async (context) => {
  const root = project(context, {
    'deno.lock': JSON.stringify({ version: '5', jsr: { '@example/library@1.0.0': { integrity: 'example' } } }),
  });
  const { fetchImpl, calls } = fakeOsv({});
  const result = await captured(() =>
    depsMain(['--online', '--json', root], { fetchImpl, cacheDirectory: cacheDirectory(context) }),
  );
  const report = JSON.parse(result.lines[0]);
  assert.equal(result.code, 2);
  assert.equal(report.scannedPackages, 0);
  assert.equal(report.dependencyCoverage.skippedIdentities, 1);
  assert.deepEqual(calls, []);
});

test('partially checked advisories preserve the existing baseline and do not mark accepted entries stale', async (context) => {
  const publicRegistry = 'https://registry.npmjs.org/';
  const lock = {
    lockfileVersion: 3,
    packages: {
      alpha: ['alpha@1.0.0', publicRegistry, {}, 'sha512-example'],
      beta: ['beta@2.0.0', publicRegistry, {}, 'sha512-example'],
    },
  };
  const root = project(context, { 'bun.lock': JSON.stringify(lock) });
  const baseline = path.join(root, 'accepted.json');
  const options = scanOptionsFor(context, { 'alpha@1.0.0': [vulnerability('LOCAL-ACCEPTED')] });
  const args = ['--online', '--json'];
  const write = [...args, '--write-baseline', baseline, root];
  assert.equal((await captured(() => depsMain(write, options))).code, 0);
  const recorded = fs.readFileSync(baseline, 'utf8');
  assert.match(recorded, /dependency-known-vulnerability/);

  lock.packages.alpha[1] = 'https://registry.example.test/';
  fs.writeFileSync(path.join(root, 'bun.lock'), JSON.stringify(lock));
  const read = await captured(() => depsMain([...args, '--baseline', baseline, root], options));
  assert.equal(read.code, 0);
  assert.equal(JSON.parse(read.lines[0]).baselineStale, null);
  const refresh = await captured(() => depsMain(write, options));
  assert.equal(refresh.code, 2);
  assert.equal(JSON.parse(refresh.lines[0]).scannedPackages, 1);
  assert.equal(fs.readFileSync(baseline, 'utf8'), recorded);
});

test('local Cargo and Bun workspace identities do not block a dependency baseline', async (context) => {
  const cargoLock = [
    'version = 4',
    '',
    '[[package]]',
    'name = "demo"',
    'version = "0.1.0"',
    'dependencies = ["serde"]',
    '',
    '[[package]]',
    'name = "serde"',
    'version = "1.0.0"',
    'source = "registry+https://github.com/rust-lang/crates.io-index"',
    '',
  ].join('\n');
  const bunLock = JSON.stringify({
    lockfileVersion: 1,
    packages: {
      shared: ['shared@workspace:packages/shared'],
      linked: ['linked@link:../linked'],
      vendored: ['vendored@file:vendor/vendored.tgz'],
      alpha: ['alpha@1.0.0', 'https://registry.npmjs.org/', {}, 'sha512-example'],
    },
  });
  context.mock.method(console, 'error', () => {});
  const lockfiles: [string, string][] = [
    ['Cargo.lock', cargoLock],
    ['bun.lock', bunLock],
  ];
  for (const [lockfile, text] of lockfiles) {
    const root = project(context, { [lockfile]: text });
    const baseline = path.join(root, 'accepted.json');
    const options = scanOptionsFor(context, {});
    const write = await captured(() => depsMain(['--online', '--json', '--write-baseline', baseline, root], options));
    assert.equal(write.code, 0, lockfile);
    assert.ok(fs.existsSync(baseline));
  }

  const privateCrate = project(context, {
    'Cargo.lock': `${cargoLock}\n[[package]]\nname = "internal"\nversion = "1.0.0"\nsource = "registry+https://example.test/index"\n`,
  });
  const blockedBaseline = path.join(privateCrate, 'accepted.json');
  const blocked = await captured(() =>
    depsMain(['--online', '--json', '--write-baseline', blockedBaseline, privateCrate], scanOptionsFor(context, {})),
  );
  assert.equal(blocked.code, 2);
  assert.equal(fs.existsSync(blockedBaseline), false);
});

test('a folder with several newer lockfiles names the ones it did not check', async (context) => {
  const root = project(context, {
    'Cargo.lock': 'version = 4\n',
    'deno.lock': JSON.stringify({ version: '5', npm: {} }),
    'bun.lock': JSON.stringify({ lockfileVersion: 1, packages: {} }),
  });
  const warnings = context.mock.method(console, 'error', () => {});
  const report = await scanDependencies(root, scanOptionsFor(context, {}));
  assert.equal(report.dependencyCoverage.lockfile, path.join(root, 'Cargo.lock'));
  const notes = warnings.mock.calls.map(({ arguments: [message] }) => String(message));
  assert.ok(
    notes.some(
      (note) =>
        note.includes('read only') && note.includes('deno.lock and bun.lock') && note.includes('were not checked'),
    ),
    notes.join('\n'),
  );
});

test('incomplete online advisory coverage blocks security edits before they are applied', async (context) => {
  const source = "declare const res: any;\nres.cookie('session', 'x', { secure: true, sameSite: 'lax' });\n";
  const root = project(context, {
    'tsconfig.json': JSON.stringify({ compilerOptions: { types: [] }, files: ['app.ts'] }),
    'app.ts': source,
    'deno.lock': JSON.stringify({ version: '5', jsr: { '@example/library@1.0.0': { integrity: 'example' } } }),
  });
  const file = path.join(root, 'app.ts');
  const report = spawnSec(context, ['--json', '--include-contextual', '-p', root]);
  const findings: Finding[] = JSON.parse(report.stdout).findings;
  const finding = findings.find(({ ruleId }) => ruleId === 'cookie-missing-security-flags');
  assert.ok(finding?.fixable && finding.id);
  const args = ['--fix', '--only', finding.id, '--no-format', '-p', root];
  const incomplete = spawnSec(context, ['--online', ...args]);
  assert.equal(incomplete.status, 2, incomplete.stderr);
  assert.equal(fs.readFileSync(file, 'utf8'), source);

  const complete = spawnSec(context, args);
  assert.equal(complete.status, 0, complete.stderr);
  assert.match(fs.readFileSync(file, 'utf8'), /httpOnly: true/);
});

test('unknown Bun text lock format is rejected before advisory lookup', async (context) => {
  const root = project(context, { 'bun.lock': '{ "lockfileVersion": 4, "packages": {} }' });
  await assert.rejects(scanDependencies(root), /bun\.lock uses an unsupported lockfile version/);
});

test('legacy Bun binary locks give the text migration command', async (context) => {
  const root = project(context, { 'bun.lockb': 'fixture' });
  await assert.rejects(scanDependencies(root), /bun\.lockb.*--save-text-lockfile/);
});

test('a transitive alias does not become a project declaration', (context) => {
  const nested = { name: 'alpha', version: '1.0.0' };
  for (const direct of [false, true]) {
    const packages = {
      '': { dependencies: direct ? { alpha: '1' } : {} },
      'node_modules/parent/node_modules/compat': nested,
      ...(direct && { 'node_modules/alpha': { version: '1.0.0' } }),
    };
    const root = project(context, { 'package-lock.json': JSON.stringify({ lockfileVersion: 3, packages }) });
    const entry = packagesOf(root)['alpha@1.0.0'];
    assert.equal(entry.direct, direct);
    assert.ok(entry.declarations.every(({ name }) => name === 'alpha'));
  }
});

test('a workspace alias points to its declared key and avoids a root-level install command', async (context) => {
  const manifest = { dependencies: { compat: 'npm:alpha@1.0.0' } };
  const packages = { '': {}, 'packages/app': manifest, 'node_modules/compat': { name: 'alpha', version: '1.0.0' } };
  const root = project(context, {
    'package-lock.json': JSON.stringify({ lockfileVersion: 3, packages }),
    'packages/app/package.json': JSON.stringify(manifest, null, 2),
  });
  const options = scanOptionsFor(context, { 'alpha@1.0.0': [vulnerability('GHSA-workspace-alias')] });
  const { findings } = await scanDependencies(root, options);
  assert.equal(findings.length, 1);
  assert.equal(findings[0].file, path.join(root, 'packages/app/package.json'));
  assert.equal(findings[0].line, 3);
  assert.equal(findings[0].ruleId, 'dependency-known-vulnerability');
  assert.match(findings[0].message, /alias compat.*alpha@1\.0\.5.*packages\/app/);
  assert.doesNotMatch(findings[0].message, /npm install/);
});

test('pnpm-lock.yaml v9 and v6 give packages, direct flags and dev-only reachability', (context) => {
  const v9 = packagesOf(project(context, { 'pnpm-lock.yaml': pnpmV9Lock }));
  assert.deepEqual(Object.keys(v9), ['@scope/gamma@3.0.0', 'alpha@1.0.0', 'beta@2.0.0', 'devtool@4.0.0']);
  const flags = (key: string) => [v9[key].direct, v9[key].dev];
  assert.deepEqual(flags('alpha@1.0.0'), [true, false]);
  assert.deepEqual(flags('@scope/gamma@3.0.0'), [false, false]);
  assert.deepEqual(flags('beta@2.0.0'), [true, true]);
  assert.deepEqual(flags('devtool@4.0.0'), [false, true]);
  assert.equal(pnpmV9Lock.split('\n')[v9['alpha@1.0.0'].line - 1], '  alpha@1.0.0:');
  const v6 = packagesOf(project(context, { 'pnpm-lock.yaml': pnpmV6Lock }));
  assert.deepEqual(Object.keys(v6), ['alpha@1.0.0', 'beta@2.0.0']);
  assert.deepEqual([v6['alpha@1.0.0'].dev, v6['beta@2.0.0'].dev], [false, true]);
});

test('malformed package-lock data fails with a lockfile diagnostic', (context) => {
  for (const text of ['null', '{"lockfileVersion":3,"packages":{"node_modules/alpha":null}}']) {
    const root = project(context, { 'package-lock.json': text });
    assert.throws(() => packagesOf(root), /Expected (?:a )?package lock/);
  }
});

test('pnpm inline map keys preserve quoted peer locators with colons', (context) => {
  const lock =
    "lockfileVersion: '9.0'\npackages: { 'alpha@1.0.0(peer@file:local)': {}, \"beta@2.0.0(peer@file:local)\": {} }";
  assert.deepEqual(Object.keys(packagesOf(project(context, { 'pnpm-lock.yaml': lock }))), [
    'alpha@1.0.0',
    'beta@2.0.0',
  ]);
});

test('pnpm empty YAML keys keep sibling packages and importers at the same indentation', (context) => {
  const lock = [
    "lockfileVersion: '9.0'",
    'importers:',
    '  :',
    '    dependencies: {}',
    '  .:',
    '    dependencies:',
    '      alpha: 1.0.0',
    'packages:',
    '  :',
    '    nested@1.0.0: {}',
    '  alpha@1.0.0: {}',
  ].join('\n');
  const packages = packagesOf(project(context, { 'pnpm-lock.yaml': lock }));
  assert.deepEqual(Object.keys(packages), ['alpha@1.0.0']);
  assert.equal(packages['alpha@1.0.0'].direct, true);
});

test('pnpm v5 peer suffixes are excluded from dependency query names and versions', (context) => {
  const lock = [
    'lockfileVersion: 5.4',
    'dependencies:',
    '  pkg: 1.2.3_peer@4.0.0',
    'packages:',
    '  /pkg/1.2.3_peer@4.0.0: {}',
    "  '/@demo/other_pkg/1.2.3_peer@1.0.0': {}",
    '  /new_pkg@2.0.0(peer@4.0.0): {}',
  ].join('\n');
  const packages = packagesOf(project(context, { 'pnpm-lock.yaml': lock }));
  assert.deepEqual(Object.keys(packages), ['pkg@1.2.3', '@demo/other_pkg@1.2.3', 'new_pkg@2.0.0']);
  assert.equal(packages['pkg@1.2.3'].direct, true);
});

test('pnpm peer variants retain one importer declaration per manifest key', (context) => {
  const lock = pnpmV9Lock.replace(
    '  alpha@1.0.0:\n    resolution:',
    '  alpha@1.0.0(peer@1.0.0): {}\n  alpha@1.0.0(peer@2.0.0):\n    resolution:',
  );
  const root = project(context, { 'pnpm-lock.yaml': lock });
  const entry = packagesOf(root)['alpha@1.0.0'];
  assert.deepEqual(entry.declarations, [{ directory: root, name: 'alpha' }]);
  assert.equal(entry.dev, false);
});

test('pnpm importer paths outside the project root are excluded from declarations while keeping the package', (context) => {
  const outer = tempDirectory(context, 'loadwise-pnpm-outer-');
  const escapedDir = path.join(outer, 'outside');
  const root = path.join(outer, 'nested', 'project');
  fs.mkdirSync(escapedDir, { recursive: true });
  fs.mkdirSync(root, { recursive: true });
  fs.writeFileSync(
    path.join(escapedDir, 'package.json'),
    JSON.stringify({ name: 'outside', dependencies: { alpha: '^1.0.0' } }, null, 2),
  );
  const lock = `lockfileVersion: '9.0'

importers:

  ../../outside:
    dependencies:
      alpha:
        specifier: ^1.0.0
        version: 1.0.0

packages:

  alpha@1.0.0:
    resolution: {integrity: sha512-aaa}
`;
  fs.writeFileSync(path.join(root, 'pnpm-lock.yaml'), lock);
  const entry = packagesOf(root)['alpha@1.0.0'];
  assert.ok(entry);
  assert.equal(entry.direct, false);
  assert.deepEqual(entry.declarations, []);
  assert.equal(createManifestLocator(root)(entry.declarations), undefined);
});

test('manifest locations reuse lines within a scan and refresh them between scans', (context) => {
  const root = project(context, { 'package.json': manifest });
  const filename = path.join(root, 'package.json');
  const locate = createManifestLocator(root);
  assert.deepEqual(locate([{ directory: root, name: 'alpha' }]), { file: filename, line: 4 });
  fs.writeFileSync(filename, '\n' + manifest);
  const declarations = [{ directory: root, name: 'beta' }];
  assert.deepEqual(locate(declarations), { file: filename, line: 7 });
  assert.deepEqual(createManifestLocator(root)(declarations), { file: filename, line: 8 });
});

test('manifest locations follow workspace links only within the lockfile root', (context) => {
  const root = project(context, { 'local/package.json': manifest });
  const external = project(context, { 'package.json': manifest });
  const workspaceLink = path.join(root, 'workspace');
  const externalLink = path.join(root, 'external');
  const linkType = process.platform === 'win32' ? 'junction' : 'dir';
  fs.symlinkSync(path.join(root, 'local'), workspaceLink, linkType);
  fs.symlinkSync(external, externalLink, linkType);
  const outside = { directory: externalLink, name: 'alpha' };
  const inside = { directory: workspaceLink, name: 'alpha' };
  const locate = createManifestLocator(root);
  assert.equal(locate([outside]), undefined);
  assert.deepEqual(locate([outside, inside]), {
    file: path.join(workspaceLink, 'package.json'),
    line: 4,
  });
});

test('yarn.lock v1 and berry give resolved versions and skip workspace entries', (context) => {
  for (const lock of [yarnV1Lock, yarnBerryLock]) {
    const packages = packagesOf(project(context, { 'yarn.lock': lock }));
    assert.deepEqual(Object.keys(packages), ['alpha@1.2.0', '@scope/gamma@3.0.0', 'beta@2.0.0']);
    assert.deepEqual([packages['alpha@1.2.0'].direct, packages['alpha@1.2.0'].dev], [true, false]);
    assert.deepEqual([packages['beta@2.0.0'].direct, packages['beta@2.0.0'].dev], [true, true]);
    assert.equal(packages['@scope/gamma@3.0.0'].direct, false);
  }
});

test('grouped Classic and Berry descriptors retain the scoped registry name', (context) => {
  const manifests = JSON.stringify({ dependencies: { '@demo/lib': '^1.0' } });
  for (const lock of [
    '"@demo/lib@^1", "@demo/lib@^1.0":\n  version "1.2.3"\n',
    '"@demo/lib@npm:^1, @demo/lib@npm:^1.0":\n  version: 1.2.3\n',
  ]) {
    const root = project(context, { 'package.json': manifests, 'yarn.lock': lock });
    const packages = packagesOf(root);
    assert.deepEqual(Object.keys(packages), ['@demo/lib@1.2.3']);
    assert.equal(packages['@demo/lib@1.2.3'].direct, true);
  }
});

test('an npm alias retains its registry identity, manifest key and production use across managers', async (context) => {
  const dependencies = { pinned: 'npm:alpha@1.0.0' };
  const npm = JSON.stringify({
    lockfileVersion: 3,
    packages: {
      '': { dependencies },
      'node_modules/pinned': { name: 'alpha', version: '1.0.0' },
    },
  });
  const yarn = '"pinned@npm:alpha@1.0.0":\n  version: 1.0.0\n  resolution: "alpha@npm:1.0.0"\n';
  const pnpm = `lockfileVersion: '9.0'
importers:
  .:
    dependencies:
      pinned:
        specifier: npm:alpha@1.0.0
        version: alpha@1.0.0
packages:
  alpha@1.0.0: {}
snapshots:
  alpha@1.0.0: {}
`;
  for (const [filename, text] of [
    ['package-lock.json', npm],
    ['pnpm-lock.yaml', pnpm],
    ['yarn.lock', yarn],
  ]) {
    const root = project(context, { 'package.json': JSON.stringify({ dependencies }, null, 2), [filename]: text });
    const { findings } = await scanDependencies(
      root,
      scanOptionsFor(context, { 'alpha@1.0.0': [vulnerability('GHSA-alias')] }),
    );
    assert.equal(findings.length, 1, filename);
    const [finding] = findings;
    assert.equal(finding.ruleId, 'dependency-known-vulnerability');
    assert.deepEqual(finding.package, {
      name: 'alpha',
      version: '1.0.0',
      direct: true,
      dev: false,
      aliases: ['pinned'],
    });
    assert.equal(finding.file, path.join(root, 'package.json'));
    assert.equal(finding.line, 3);
    assert.equal(finding.contextualReason, undefined);
    assert.match(finding.message, /alias pinned/);
    assert.doesNotMatch(finding.message, /npm install|pnpm add|yarn add|overrides|resolutions/);
    fs.writeFileSync(path.join(root, filename), text.replaceAll('1.0.0', '1.0.1'));
    fs.writeFileSync(path.join(root, 'package.json'), JSON.stringify({ dependencies: { pinned: 'npm:alpha@1.0.1' } }));
    const safe = await scanDependencies(
      root,
      scanOptionsFor(context, { 'alpha@1.0.0': [vulnerability('GHSA-alias')] }),
    );
    assert.deepEqual(safe.findings, []);
  }
});

test('a workspace alias and canonical root package retain their own manifest keys', async (context) => {
  const rootManifest = { dependencies: { pinned: 'npm:beta@1', alpha: '^1' } };
  const workspace = { dependencies: { pinned: 'npm:alpha@1' } };
  const root = project(context, {
    'package.json': JSON.stringify(rootManifest, null, 2),
    'packages/app/package.json': JSON.stringify(workspace, null, 2),
    'package-lock.json': JSON.stringify({
      lockfileVersion: 3,
      packages: {
        '': rootManifest,
        'packages/app': workspace,
        'node_modules/alpha': { version: '1.0.0' },
        'node_modules/pinned': { name: 'beta', version: '1.0.0' },
        'packages/app/node_modules/pinned': { name: 'alpha', version: '1.0.0' },
      },
    }),
  });
  const result = await scanDependencies(
    root,
    scanOptionsFor(context, { 'alpha@1.0.0': [vulnerability('GHSA-alpha')] }),
  );
  assert.equal(result.findings.length, 1);
  const [finding] = result.findings;
  const declaration = fs.readFileSync(finding.file, 'utf8').split('\n')[finding.line - 1];
  assert.match(declaration, /"alpha": "\^1"|"pinned": "npm:alpha@1"/);
  assert.match(finding.message, /\.\/package\.json \(alpha\)/);
  assert.match(finding.message, /packages\/app\/package\.json \(pinned\)/);
});

test('Yarn skips local locators without losing a later registry selector or commas within the range', (context) => {
  const lock = '"alpha@file:./local,dir", "alpha@>=1,<2":\n  version "1.0.0"\n';
  const root = project(context, {
    'yarn.lock': lock,
    'package.json': JSON.stringify({ dependencies: { alpha: '>=1,<2' } }),
  });
  assert.equal(packagesOf(root)['alpha@1.0.0'].direct, true);
});

test('malformed OSV query ids and cached summaries are refreshed', async (context) => {
  const cache = cacheDirectory(context);
  const now = Date.now();
  const queries = { 'alpha@1.0.0': { at: now, ids: [null] }, 'beta@2.0.0': { at: now, ids: ['BETA'] } };
  const vulnerabilities = { BETA: { at: now, vulnerability: { id: 'BETA', withdrawn: 'invalid' } } };
  fs.writeFileSync(path.join(cache, 'osv-npm-v1.json'), JSON.stringify({ queries, vulnerabilities }));
  const osv = fakeOsv({ 'alpha@1.0.0': [vulnerability('ALPHA')], 'beta@2.0.0': [vulnerability('BETA')] });
  const result = await findVulnerabilities(
    [
      { name: 'alpha', version: '1.0.0' },
      { name: 'beta', version: '2.0.0' },
    ],
    { cacheDirectory: cache, now, fetchImpl: osv.fetchImpl },
  );
  assert.equal(result.get('alpha@1.0.0')?.[0].id, 'ALPHA');
  assert.equal(result.get('beta@2.0.0')?.[0].id, 'BETA');
});

test('grouped Yarn selectors retain the declared aliases and uncertain workspace reachability', async (context) => {
  const root = project(context, {
    'package.json': JSON.stringify({ devDependencies: { first: 'npm:alpha@^1', second: 'npm:alpha@^1' } }, null, 2),
    'yarn.lock': `__metadata:
  version: 8
"alpha@npm:^1, first@npm:alpha@^1, second@npm:alpha@^1":
  version: 1.0.0
"app@workspace:packages/app":
  version: 0.0.0-use.local
  dependencies:
    alpha: "npm:>=1 <2"
`,
  });
  const result = await scanDependencies(
    root,
    scanOptionsFor(context, { 'alpha@1.0.0': [vulnerability('GHSA-alpha')] }),
  );
  const [finding] = result.findings;
  assert.equal(result.findings.length, 1);
  assert.equal(finding.file, path.join(root, 'package.json'));
  assert.equal(finding.line, 3);
  assert.equal(finding.contextualReason, undefined);
  assert.match(finding.message, /alias first, second/);
});

test('Yarn retains production-reachable versions and classifies dev-only releases by resolved edge', async (context) => {
  const declarations = { dependencies: { runtime: '^1' }, devDependencies: { alpha: '^1', tool: '^1' } };
  const lock = `"runtime@npm:^1":
  version: 1.0.0
  dependencies:
    alpha: "npm:^2"
    shared: "npm:^3"
"alpha@npm:^1":
  version: 1.0.0
"alpha@npm:^2":
  version: 2.0.0
"tool@npm:^1":
  version: 1.1.0
  dependencies:
    shared: "npm:^3"
"shared@npm:^3":
  version: 3.1.0
`;
  const root = project(context, { 'package.json': JSON.stringify(declarations, null, 2), 'yarn.lock': lock });
  const packages = packagesOf(root);
  assert.deepEqual([packages['alpha@2.0.0'].direct, packages['alpha@2.0.0'].dev], [false, false]);
  assert.deepEqual([packages['alpha@1.0.0'].direct, packages['alpha@1.0.0'].dev], [true, true]);
  assert.deepEqual([packages['shared@3.1.0'].direct, packages['shared@3.1.0'].dev], [false, false]);
  const { findings } = await scanDependencies(
    root,
    scanOptionsFor(context, { 'alpha@2.0.0': [vulnerability('GHSA-yarn-edge')] }),
  );
  assert.equal(findings[0].file, path.join(root, 'yarn.lock'));
  assert.equal(findings[0].ruleId, 'dependency-known-vulnerability');
  assert.equal(lock.split('\n')[findings[0].line - 1], '"alpha@npm:^2":');
  assert.equal(findings[0].contextualReason, undefined);
  fs.writeFileSync(path.join(root, 'yarn.lock'), lock.replace('alpha: "npm:^2"', 'alpha: "npm:unknown"'));
  assert.equal(packagesOf(root)['alpha@1.0.0'].dev, false);
});

test('a vulnerable direct dependency is one finding at its package.json line with an install command', async (context) => {
  const root = project(context, { 'package-lock.json': npmLock });
  const options = scanOptionsFor(context, {
    'alpha@1.0.0': [
      vulnerability('GHSA-aaaa-bbbb-cccc'),
      vulnerability('GHSA-dddd-eeee-ffff', { database_specific: { severity: 'CRITICAL' } }),
    ],
  });
  const { findings } = await scanDependencies(root, options);
  assert.equal(findings.length, 1);
  const [finding] = findings;
  assert.equal(finding.ruleId, 'dependency-known-vulnerability');
  assert.equal(finding.file, path.join(root, 'package.json'));
  assert.equal(finding.line, 4);
  assert.equal(finding.severity, 'critical');
  assert.equal(finding.fixedVersion, '1.0.5');
  assert.equal(finding.contextualReason, undefined);
  assert.match(
    finding.message,
    /alpha@1\.0\.0 has 2 known vulnerabilities \(GHSA-aaaa-bbbb-cccc, GHSA-dddd-eeee-ffff\)/,
  );
  assert.match(finding.message, /Fix: npm install alpha@1\.0\.5/);
});

async function defaultDependencyRun(context: TestContext, advisory: OsvRecord) {
  // No opt-in config: the strict default decides what is shown.
  const root = tempProject(
    context,
    { 'package.json': manifest, 'package-lock.json': npmLock },
    {
      prefix: 'loadwise-deps-default-',
    },
  );
  const result = await captured(() =>
    depsMain(['--online', '--json', root], scanOptionsFor(context, { 'alpha@1.0.0': [advisory] })),
  );
  const findings: Finding[] = JSON.parse(result.lines[0]).findings;
  return { code: result.code, findings };
}

test('an advisory whose affected range holds the locked version is confirmed, shown by default and fails', async (context) => {
  for (const advisory of [
    vulnerability('GHSA-rang-ehol-dsit'),
    vulnerability('GHSA-list-edve-rsio', {
      affected: [{ package: { ecosystem: 'npm', name: 'alpha' }, versions: ['1.0.0'], ranges: [] }],
    }),
  ]) {
    const { code, findings } = await defaultDependencyRun(context, advisory);
    assert.equal(code, 1, advisory.id);
    assert.equal(findings.length, 1, advisory.id);
    assert.equal(findings[0].confidence, 'confirmed');
    assert.match(findings[0].confidenceReason ?? '', /locked version 1\.0\.0/);
  }
});

test('a confirmed finding takes its severity and impact only from the advisories that hold the locked version', async (context) => {
  const root = project(context, { 'package-lock.json': npmLock });
  const affecting = (version: string) => ({
    affected: [{ package: { ecosystem: 'npm', name: 'alpha' }, versions: [version], ranges: [] }],
  });
  const options = scanOptionsFor(context, {
    'alpha@1.0.0': [
      vulnerability('GHSA-loca-lmat-chlo', { database_specific: { severity: 'LOW' }, ...affecting('1.0.0') }),
      vulnerability('GHSA-othe-rver-sion', { database_specific: { severity: 'CRITICAL' }, ...affecting('2.0.0') }),
    ],
  });
  const { findings } = await scanDependencies(root, options);
  assert.equal(findings.length, 1);
  const [finding] = findings;
  assert.equal(finding.confidence, 'confirmed');
  assert.equal(finding.severity, 'low');
  assert.equal(finding.impactLevel, 'low');
  assert.match(finding.message, /has 2 known vulnerabilities .*highest confirmed severity low/);
  assert.match(finding.confidenceReason ?? '', /GHSA-loca-lmat-chlo; the other advisories/);
  const advisories: { id: string; severity: string }[] = JSON.parse(JSON.stringify(finding.advisories));
  assert.deepEqual(
    advisories.map(({ id, severity }) => [id, severity]),
    [
      ['GHSA-loca-lmat-chlo', 'low'],
      ['GHSA-othe-rver-sion', 'critical'],
    ],
  );
});

test('an advisory whose affected data does not resolve the locked version stays hidden by default', async (context) => {
  for (const advisory of [
    vulnerability('GHSA-outs-ider-ange', {
      affected: [
        {
          package: { ecosystem: 'npm', name: 'alpha' },
          ranges: [{ type: 'SEMVER', events: [{ introduced: '2.0.0' }, { fixed: '2.0.1' }] }],
        },
      ],
    }),
    vulnerability('GHSA-gito-nlyr-ange', {
      affected: [
        {
          package: { ecosystem: 'npm', name: 'alpha' },
          ranges: [{ type: 'GIT', events: [{ introduced: '0' }] }],
        },
      ],
    }),
  ]) {
    const { code, findings } = await defaultDependencyRun(context, advisory);
    assert.equal(code, 0, advisory.id);
    assert.deepEqual(findings, [], advisory.id);
  }
});

function projectWithNpmAdvisoryPaths(context: TestContext) {
  const lock = JSON.stringify(
    {
      lockfileVersion: 3,
      packages: {
        '': { dependencies: { alpha: '^1' } },
        'packages/web': { dependencies: { beta: '^2' } },
        'node_modules/alpha': { version: '1.0.0', dependencies: { leaf: '^3', 'direct-only': '^1' } },
        'node_modules/leaf': { version: '3.0.0' },
        'packages/web/node_modules/beta': { version: '2.0.0', optionalDependencies: { leaf: '^3' } },
        'packages/web/node_modules/beta/node_modules/leaf': { version: '3.0.0' },
        'node_modules/orphan': { version: '4.0.0' },
      },
    },
    null,
    2,
  );
  const root = project(context, { 'package-lock.json': lock });
  const options = scanOptionsFor(context, {
    'leaf@3.0.0': [vulnerability('LOCAL-LEAF')],
    'orphan@4.0.0': [vulnerability('LOCAL-ORPHAN')],
  });
  return { root, options };
}

test('npm advisory paths are expanded only for the report fields a consumer reads', async (context) => {
  const { root, options } = projectWithNpmAdvisoryPaths(context);
  const { findings } = await scanDependencies(root, options);
  const affected = findings[0];
  assert.ok(affected.package && typeof affected.package === 'object');
  const details = affected.package;
  const deferred = (object: object, field: string) =>
    typeof Object.getOwnPropertyDescriptor(object, field)?.get === 'function';
  assert.ok(Object.keys(affected).includes('message'));
  assert.ok(Object.keys(details).includes('dependencyPaths'));
  assert.ok(deferred(affected, 'message') && deferred(details, 'dependencyPaths'));
  assignFindingIds(findings, root);
  const baseline = {
    pillar: 'security' as const,
    findings,
    projectRoot: root,
    idRoot: root,
    absoluteFileOf: (finding: Finding) => finding.file ?? '',
  };
  const written = applyBaselineOptions({ ...baseline, options: { writeBaseline: {} } });
  assert.ok(written && 'written' in written && written.written === findings.length);
  const hidden = applyBaselineOptions({ ...baseline, options: { baseline: {} } });
  assert.ok(hidden && 'hidden' in hidden && hidden.hidden === findings.length);
  assert.ok(deferred(affected, 'message') && deferred(details, 'dependencyPaths'));
  assert.match(affected.message, /Dependency paths:/);
  assert.equal(deferred(affected, 'message'), false);
  assert.ok(deferred(details, 'dependencyPaths'));
  const paths: unknown = Reflect.get(details, 'dependencyPaths');
  assert.ok(Array.isArray(paths));
  assert.equal(Reflect.get(details, 'dependencyPaths'), paths);
  assert.equal(Object.getOwnPropertyDescriptor(details, 'dependencyPaths')?.writable, true);

  const fresh = (await scanDependencies(root, options)).findings[0];
  assert.ok(fresh.package && typeof fresh.package === 'object');
  assert.deepEqual(Reflect.get(fresh.package, 'dependencyPaths'), paths);
  assert.ok(deferred(fresh, 'message'));
  fresh.message = 'updated';
  assert.equal(fresh.message, 'updated');
});

test('npm transitive advisories show the resolved path to every installed occurrence', async (context) => {
  const { root, options } = projectWithNpmAdvisoryPaths(context);
  const { findings } = await scanDependencies(root, options);
  assert.equal(findings.length, 2);
  assert.match(findings[0].message, /alpha@1\.0\.0 → leaf@3\.0\.0/);
  assert.match(findings[0].message, /packages\/web: beta@2\.0\.0 → leaf@3\.0\.0/);
  assert.ok(findings[0].package && typeof findings[0].package === 'object');
  assert.deepEqual(Reflect.get(findings[0].package, 'dependencyPaths'), [
    { project: '.', location: 'node_modules/leaf', dependencies: ['alpha@1.0.0', 'leaf@3.0.0'] },
    {
      project: 'packages/web',
      location: 'packages/web/node_modules/beta/node_modules/leaf',
      dependencies: ['beta@2.0.0', 'leaf@3.0.0'],
    },
  ]);
  assert.doesNotMatch(findings[1].message, /Dependency paths/);
  assert.ok(findings[1].package && typeof findings[1].package === 'object');
  assert.equal(Reflect.get(findings[1].package, 'dependencyPaths'), undefined);
});

test('npm advisory paths follow installed peers at or above the declaring package', async (context) => {
  const lock = JSON.stringify({
    lockfileVersion: 3,
    packages: {
      '': { dependencies: { container: '^1' } },
      'node_modules/container': { version: '1.0.0', dependencies: { '@scope/consumer': '^1' } },
      'node_modules/container/node_modules/@scope/consumer': {
        version: '1.0.0',
        peerDependencies: { peer: '^2', 'optional-peer': '^1' },
        peerDependenciesMeta: { 'optional-peer': { optional: true } },
      },
      'node_modules/container/node_modules/peer': { version: '2.0.0', peer: true },
      'node_modules/unrelated/node_modules/optional-peer': { version: '1.0.0' },
    },
  });
  const root = project(context, { 'package-lock.json': lock });
  const options = scanOptionsFor(context, {
    'peer@2.0.0': [vulnerability('LOCAL-PEER')],
    'optional-peer@1.0.0': [vulnerability('LOCAL-OPTIONAL-PEER')],
  });
  const { findings } = await scanDependencies(root, options);
  const peer = findingOfPackage(findings, 'peer');
  assert.match(peer.message, /container@1\.0\.0 → @scope\/consumer@1\.0\.0 → peer@2\.0\.0/);
  assert.doesNotMatch(findingOfPackage(findings, 'optional-peer').message, /Dependency paths/);
});

test('a transitive dependency gets an overrides hint at its lockfile line and a dev-only one is contextual', async (context) => {
  const root = project(context, { 'package-lock.json': npmLock });
  const options = scanOptionsFor(context, {
    '@scope/gamma@3.0.0': [
      vulnerability('GHSA-gggg', {
        database_specific: {},
        severity: [{ type: 'CVSS_V3', score: 'CVSS:3.1/AV:N/AC:L/PR:N/UI:N/S:U/C:H/I:H/A:H' }],
        affected: [
          {
            package: { ecosystem: 'npm', name: '@scope/gamma' },
            ranges: [{ type: 'SEMVER', events: [{ introduced: '0' }, { fixed: '3.1.0' }] }],
          },
        ],
      }),
    ],
    'beta@2.0.0': [vulnerability('GHSA-hhhh', { database_specific: { severity: 'MODERATE' }, affected: [] })],
  });
  const { findings } = await scanDependencies(root, options);
  const gamma = findingOfPackage(findings, '@scope/gamma');
  assert.equal(gamma.file, path.join(root, 'package-lock.json'));
  assert.equal(gamma.severity, 'critical');
  assert.match(gamma.message, /"overrides": \{ "@scope\/gamma": "3\.1\.0" \}/);
  const beta = findingOfPackage(findings, 'beta');
  assert.equal(beta.contextualReason, 'development-only dependency');
  assert.equal(beta.severity, 'medium');
  assert.equal(beta.fixedVersion, undefined);
  assert.match(beta.message, /advisory records do not establish a fixed version/);
});

test('an alias CVE is not reported next to its GHSA and the CVSS calculator matches known scores', async (context) => {
  const root = project(context, { 'package-lock.json': npmLock });
  const options = scanOptionsFor(context, {
    'alpha@1.0.0': [
      vulnerability('GHSA-aaaa', { aliases: ['CVE-2020-1'] }),
      vulnerability('CVE-2020-1', { aliases: ['GHSA-aaaa'] }),
    ],
  });
  const { findings } = await scanDependencies(root, options);
  assert.match(findings[0].message, /1 known vulnerability \(GHSA-aaaa\)/);
  assert.equal(cvssScore('CVSS_V3', 'CVSS:3.1/AV:N/AC:L/PR:N/UI:N/S:U/C:H/I:H/A:H'), 9.8);
  assert.equal(cvssScore('CVSS_V3', 'CVSS:3.1/AV:N/AC:L/PR:N/UI:R/S:C/C:L/I:L/A:N'), 6.1);
});

test('CVSS v2 base scores accept OSV vectors and reject missing, invalid or duplicate metrics', () => {
  assert.equal(cvssScore('CVSS_V2', 'AV:N/AC:L/Au:N/C:N/I:N/A:C'), 7.8);
  assert.equal(cvssScore('CVSS_V2', 'AV:N/AC:L/Au:N/C:C/I:C/A:C'), 10);
  assert.equal(cvssScore('CVSS_V2', 'AV:N/AC:L/Au:N/C:N/I:N/A:N'), 0);
  assert.equal(cvssScore('CVSS_V2', 'AV:N/AC:L/Au:N/C:N/I:N'), undefined);
  assert.equal(cvssScore('CVSS_V2', 'AV:N/AC:L/Au:N/C:H/I:N/A:N'), undefined);
  assert.equal(cvssScore('CVSS_V2', 'AV:N/AC:L/Au:N/C:N/I:N/A:N/A:C'), undefined);
  assert.equal(cvssScore('CVSS_V2', 'CVSS:3.1/AV:N/AC:L/PR:N/UI:N/S:U/C:H/I:H/A:H'), undefined);
});

test('OSV advisories with only CVSS v2 metrics keep a known severity', async (context) => {
  const root = project(context, { 'package-lock.json': npmLock });
  const severity = [{ type: 'CVSS_V2', score: 'AV:N/AC:L/Au:N/C:N/I:N/A:C' }];
  const options = scanOptionsFor(context, {
    'alpha@1.0.0': [vulnerability('GHSA-v2', { database_specific: {}, severity })],
  });
  const { findings } = await scanDependencies(root, options);
  assert.equal(findingOfPackage(findings, 'alpha').severity, 'high');
});

test('dependency thresholds use v4 scores, retain database precedence and identify unknown severity', async (context) => {
  const root = project(context, { 'package-lock.json': npmLock });
  const vector = 'CVSS:4.0/AV:L/AC:L/AT:N/PR:N/UI:N/VC:H/VI:H/VA:H/SC:H/SI:H/SA:H';
  const severity = [{ type: 'CVSS_V4', score: vector }];
  const options = scanOptionsFor(context, {
    'alpha@1.0.0': [vulnerability('GHSA-v4', { database_specific: {}, severity })],
    '@scope/gamma@3.0.0': [vulnerability('GHSA-low', { database_specific: { severity: 'LOW' }, severity })],
    'beta@2.0.0': [
      vulnerability('GHSA-unscored', {
        database_specific: {},
        severity: [{ type: 'CVSS_V4', score: 'CVSS:4.0/AV:N' }],
      }),
    ],
  });
  const high = await captured(() => depsMain(['--online', '--min-impact', 'high', '--json', root], options));
  assert.equal(high.code, 1);
  const highFindings = JSON.parse(high.lines[0]).findings;
  assert.equal(highFindings.length, 1);
  assert.equal(highFindings[0].severity, 'critical');
  const { findings } = await scanDependencies(root, options);
  assert.equal(findingOfPackage(findings, '@scope/gamma').severity, 'low');
  const unknown = findingOfPackage(findings, 'beta');
  assert.equal(unknown.severity, 'unknown');
  assert.equal(unknown.impactLevel, 'medium');
  assert.match(unknown.message, /severity unknown/);
});

test('malformed v4 records and lower v4 scores cannot mask a known v3 critical rating', async (context) => {
  const root = project(context, { 'package-lock.json': npmLock });
  const options = scanOptionsFor(context, {
    'alpha@1.0.0': [
      vulnerability('GHSA-mixed', {
        database_specific: {},
        severity: [
          JSON.parse('{"type":"CVSS_V4"}'),
          { type: 'CVSS_V4', score: 'CVSS:4.0/AV:N/AC:L/AT:N/PR:N/UI:N/VC:N/VI:N/VA:N/SC:N/SI:N/SA:N' },
          { type: 'CVSS_V3', score: 'CVSS:3.1/AV:N/AC:L/PR:N/UI:N/S:U/C:H/I:H/A:H' },
        ],
      }),
    ],
  });
  const critical = await captured(() => depsMain(['--online', '--min-impact', 'critical', '--json', root], options));
  assert.equal(critical.code, 1);
  assert.equal(JSON.parse(critical.lines[0]).findings[0].severity, 'critical');
});

test('malformed alias and severity containers do not hide or combine unrelated records', async (context) => {
  const root = project(context, { 'package-lock.json': npmLock });
  const options = scanOptionsFor(context, {
    'alpha@1.0.0': [
      vulnerability('GHSA-known', { aliases: ['CVE-partial'] }),
      vulnerability('CVE-partial', JSON.parse('{"aliases":{},"database_specific":{},"severity":{}}')),
      vulnerability('GHSA-distinct', JSON.parse('{"aliases":"invalid"}')),
      vulnerability('GHSA-other', JSON.parse('{"aliases":"invalid"}')),
    ],
  });
  const result = await captured(() => depsMain(['--online', '--json', root], options));
  assert.equal(result.code, 1);
  const [finding] = JSON.parse(result.lines[0]).findings;
  assert.equal(finding.severity, 'high');
  assert.deepEqual(
    finding.advisories.map(({ id }: { id: string }) => id),
    ['GHSA-distinct', 'GHSA-known', 'GHSA-other'],
  );
  assert.equal(cvssScore('CVSS_V3', 'CVSS:3.1/AV:N/AC:L/PR:N/UI:N/C:H/I:H/A:H'), undefined);
});

test('a malformed second vector cannot raise a low dependency advisory above a high impact threshold', async (context) => {
  const root = project(context, { 'package-lock.json': npmLock });
  const options = scanOptionsFor(context, {
    'alpha@1.0.0': [
      vulnerability('GHSA-low', {
        database_specific: {},
        severity: [
          { type: 'CVSS_V3', score: 'CVSS:3.1/AV:P/AC:H/PR:H/UI:R/S:U/C:L/I:N/A:N' },
          { type: 'CVSS_V3', score: 'CVSS:3.1/AV:N/AC:L/PR:N/UI:N/S:U/C:H/I:H/A:H/C:H' },
        ],
      }),
    ],
  });
  const high = await captured(() => depsMain(['--online', '--min-impact', 'high', '--json', root], options));
  assert.equal(high.code, 0);
  assert.deepEqual(JSON.parse(high.lines[0]).findings, []);
  assert.equal((await scanDependencies(root, options)).findings[0].severity, 'low');
});

test('shared and transitive advisory aliases retain the highest known severity for a preferred ID', async (context) => {
  const root = project(context, { 'package-lock.json': npmLock });
  const options = scanOptionsFor(context, {
    'alpha@1.0.0': [
      vulnerability('CVE-1', { aliases: ['ABSENT-ID', 'LOCAL-1'], database_specific: {} }),
      vulnerability('GHSA-preferred', { aliases: ['ABSENT-ID'], database_specific: {} }),
      vulnerability('LOCAL-1', { database_specific: { severity: 'CRITICAL' } }),
      vulnerability('UNRELATED', { database_specific: { severity: 'LOW' } }),
    ],
  });
  const high = await captured(() => depsMain(['--online', '--min-impact', 'high', '--json', root], options));
  assert.equal(high.code, 1);
  const [finding] = JSON.parse(high.lines[0]).findings;
  assert.equal(finding.severity, 'critical');
  assert.deepEqual(
    finding.advisories.map(({ id, severity }: { id: string; severity: string }) => [id, severity]),
    [
      ['GHSA-preferred', 'critical'],
      ['UNRELATED', 'low'],
    ],
  );
});

test('alias records retain usable fixed versions and exclude any boundary still affected by an equivalent record', async (context) => {
  const root = project(context, { 'package-lock.json': npmLock });
  const alias = 'CVE-alias';
  const id = 'GHSA-original';
  const fixed = vulnerability(id, { aliases: [alias] });
  const versionsOnly = vulnerability(alias, {
    affected: [{ package: { name: 'alpha', ecosystem: 'npm' }, versions: ['1.0.0'] }],
  });
  const known = await scanDependencies(root, scanOptionsFor(context, { 'alpha@1.0.0': [fixed, versionsOnly] }));
  assert.equal(known.findings[0].fixedVersion, '1.0.5');
  const reintroduced = vulnerability(id, {
    aliases: [alias],
    affected: [
      {
        package: { name: 'alpha', ecosystem: 'npm' },
        ranges: [
          {
            type: 'SEMVER',
            events: [{ introduced: '0' }, { fixed: '2.0.0' }, { introduced: '3.0.0' }, { fixed: '4.0.0' }],
          },
        ],
      },
    ],
  });
  const second = vulnerability(alias, {
    affected: [
      {
        package: { name: 'alpha', ecosystem: 'npm' },
        ranges: [
          { type: 'SEMVER', events: [{ introduced: '0' }, { last_affected: '1.0.0' }] },
          { type: 'SEMVER', events: [{ introduced: '2.5.0' }, { fixed: '3.0.0' }] },
        ],
      },
    ],
  });
  const union = await scanDependencies(root, scanOptionsFor(context, { 'alpha@1.0.0': [reintroduced, second] }));
  assert.equal(union.findings[0].fixedVersion, '2.0.0');
});

test('requests are batched at 1000 packages and carry only names and versions', async (context) => {
  const entries = Array.from({ length: 2500 }, (_, index) => [`node_modules/pkg-${index}`, { version: '1.0.0' }]);
  const lock = JSON.stringify({ lockfileVersion: 3, packages: { '': {}, ...Object.fromEntries(entries) } });
  const root = project(context, { 'package-lock.json': lock });
  const { fetchImpl, calls } = fakeOsv({});
  await scanDependencies(root, { fetchImpl, cacheDirectory: cacheDirectory(context) });
  assert.deepEqual(
    calls.map(({ body }) => body?.queries.length),
    [1000, 1000, 500],
  );
  const [firstBody] = calls.map(({ body }) => body);
  assert.ok(firstBody);
  assert.deepEqual(firstBody.queries[0], { package: { name: 'pkg-0', ecosystem: 'npm' }, version: '1.0.0' });
  assert.deepEqual(Object.keys(firstBody), ['queries']);
});

test('a second run within 24 hours is served from the cache and an older cache is refreshed', async (context) => {
  const root = project(context, { 'package-lock.json': npmLock });
  const cache = cacheDirectory(context);
  const osv = fakeOsv({ 'alpha@1.0.0': [vulnerability('GHSA-aaaa')] });
  const start = Date.now();
  const scanAt = (now: number) => scanDependencies(root, { fetchImpl: osv.fetchImpl, cacheDirectory: cache, now });
  const first = await scanAt(start);
  const callsAfterFirst = osv.calls.length;
  assert.equal(callsAfterFirst, 2);
  const second = await scanAt(start + 60_000);
  assert.equal(osv.calls.length, callsAfterFirst);
  assert.deepEqual(second.findings, first.findings);
  await scanAt(start + dayMs + 60_000);
  assert.equal(osv.calls.length, callsAfterFirst * 2);
});

test('an oversized but otherwise fresh OSV cache is replaced', async (context) => {
  const root = project(context, { 'package-lock.json': npmLock });
  const cache = cacheDirectory(context);
  const osv = fakeOsv({});
  const scan = () => scanDependencies(root, { fetchImpl: osv.fetchImpl, cacheDirectory: cache });
  await scan();
  const cacheFile = path.join(cache, 'osv-ecosystem-v2.json');
  const originalSize = fs.statSync(cacheFile).size;
  const padding = Buffer.alloc(1024 * 1024, ' ');
  for (let i = 0; i < 32; i++) fs.appendFileSync(cacheFile, padding);
  await scan();
  assert.equal(osv.calls.length, 2);
  assert.equal(fs.statSync(cacheFile).size, originalSize);
});

test('a network failure rejects with a clear message instead of passing', async (context) => {
  const root = project(context, { 'package-lock.json': npmLock });
  const unreachable = async () => {
    throw new TypeError('fetch failed', { cause: { code: 'ENOTFOUND' } });
  };
  await assert.rejects(
    scanDependencies(root, { fetchImpl: unreachable, cacheDirectory: cacheDirectory(context) }),
    /Could not reach the OSV vulnerability database \(ENOTFOUND\)/,
  );
  const unavailable = async () => new Response(null, { status: 503, headers: { 'Retry-After': '0' } });
  await assert.rejects(
    scanDependencies(root, { fetchImpl: unavailable, cacheDirectory: cacheDirectory(context) }),
    /HTTP 503/,
  );
});

test('OSV gives each healthy request its own timeout across a long lookup', async (context) => {
  let elapsed = 0;
  const deadlines = new Map<AbortSignal, number>();
  context.mock.method(AbortSignal, 'timeout', (duration: number) => {
    const signal = new AbortController().signal;
    deadlines.set(signal, elapsed + duration);
    return signal;
  });
  let calls = 0;
  const fetchImpl: typeof fetch = async (_url, init) => {
    elapsed += 16_000;
    assert.ok(init?.signal && elapsed < (deadlines.get(init.signal) ?? 0));
    return ++calls === 1
      ? Response.json({ results: [{ vulns: [{ id: 'LOCAL-TEST-1' }] }] })
      : Response.json({ id: 'LOCAL-TEST-1' });
  };
  const found = await findVulnerabilities([{ name: 'local-fixture-package', version: '1.0.0' }], {
    cacheDirectory: tempDirectory(context),
    fetchImpl,
  });
  assert.equal(found.get('local-fixture-package@1.0.0')?.[0].id, 'LOCAL-TEST-1');
  assert.equal(calls, 2);
});

test('OSV retries transient batch and detail responses with separate initial request timeouts', async (context) => {
  const cacheDirectory = tempDirectory(context);
  const calls: { url: string; signal?: AbortSignal | null }[] = [];
  const fetchImpl: typeof fetch = async (input, init) => {
    const url = String(input);
    calls.push({ url, signal: init?.signal });
    switch (calls.length) {
      case 1:
        return new Response(null, { status: 429, headers: { 'Retry-After': '0' } });
      case 2:
        return Response.json({ results: [{ vulns: [{ id: 'LOCAL-TEST-1' }] }] });
      case 3:
        return new Response(null, { status: 503, headers: { 'Retry-After': '0' } });
      default:
        return Response.json({ id: 'LOCAL-TEST-1' });
    }
  };
  const found = await findVulnerabilities([{ name: 'local-fixture-package', version: '1.0.0' }], {
    cacheDirectory,
    fetchImpl,
  });
  assert.equal(found.get('local-fixture-package@1.0.0')?.[0].id, 'LOCAL-TEST-1');
  assert.equal(calls.length, 4);
  assert.equal(calls[0].url, calls[1].url);
  assert.equal(calls[2].url, calls[3].url);
  assert.ok(calls[0].signal);
  assert.ok(calls.every(({ signal }) => signal));
  assert.notEqual(calls[0].signal, calls[2].signal);
});

test('OSV retry time spent reading one response reduces the allowance for later retry delays', async (context) => {
  let elapsed = 0;
  context.mock.method(performance, 'now', () => elapsed);
  let calls = 0;
  const fetchImpl: typeof fetch = async () => {
    switch (++calls) {
      case 1:
        return new Response(null, { status: 429, headers: { 'Retry-After': '0' } });
      case 2: {
        const response = Response.json({ results: [{ vulns: [{ id: 'LOCAL-TEST-1' }] }] });
        const readBody = response.json.bind(response);
        context.mock.method(response, 'json', () => {
          elapsed += 15_000;
          return readBody();
        });
        return response;
      }
      default:
        return new Response(null, { status: 503, headers: { 'Retry-After': '20' } });
    }
  };
  await assert.rejects(
    findVulnerabilities([{ name: 'local-fixture-package', version: '1.0.0' }], {
      cacheDirectory: tempDirectory(context),
      fetchImpl,
    }),
    /HTTP 503/,
  );
  assert.equal(calls, 3);
});

test('parallel OSV detail retries share the same elapsed retry window', async (context) => {
  const ids = ['LOCAL-FIRST', 'LOCAL-SECOND'];
  const attempted = new Set<string>();
  const signals: AbortSignal[] = [];
  const bothRetrying = Promise.withResolvers<void>();
  const fetchImpl: typeof fetch = async (input, init) => {
    const url = String(input);
    if (url.endsWith('/querybatch')) return Response.json({ results: [{ vulns: ids.map((id) => ({ id })) }] });
    if (!attempted.has(url)) {
      attempted.add(url);
      return new Response(null, { status: 503, headers: { 'Retry-After': '0' } });
    }
    assert.ok(init?.signal);
    signals.push(init.signal);
    if (signals.length === ids.length) bothRetrying.resolve();
    await bothRetrying.promise;
    return Response.json({ id: url.split('/').at(-1) });
  };
  const found = await findVulnerabilities([{ name: 'local-fixture-package', version: '1.0.0' }], {
    cacheDirectory: tempDirectory(context),
    fetchImpl,
  });
  assert.equal(found.get('local-fixture-package@1.0.0')?.length, ids.length);
  assert.equal(signals.length, ids.length);
  assert.equal(signals[0], signals[1]);
});

test('OSV retries a transient transport failure but leaves certificate failures alone', async (context) => {
  for (const code of ['ECONNRESET', 'CERT_HAS_EXPIRED']) {
    let attempts = 0;
    const fetchImpl: typeof fetch = async () => {
      if (++attempts === 1) throw new TypeError('fetch failed', { cause: { code } });
      return Response.json({ results: [{}] });
    };
    const lookup = findVulnerabilities([{ name: 'local-fixture-package', version: '1.0.0' }], {
      fetchImpl,
      cacheDirectory: tempDirectory(context),
    });
    if (code === 'ECONNRESET') await lookup;
    else await assert.rejects(lookup, /CERT_HAS_EXPIRED/);
    assert.equal(attempts, code === 'ECONNRESET' ? 2 : 1);
  }
});

test('OSV caps retries when the transport fails while reading the response body', async (context) => {
  let attempts = 0;
  const fetchImpl: typeof fetch = async () => {
    attempts++;
    return new Response(
      new ReadableStream({
        start(controller) {
          controller.error(new TypeError('terminated', { cause: { code: 'UND_ERR_SOCKET' } }));
        },
      }),
    );
  };
  await assert.rejects(
    findVulnerabilities([{ name: 'local-fixture-package', version: '1.0.0' }], {
      fetchImpl,
      cacheDirectory: tempDirectory(context),
    }),
    /UND_ERR_SOCKET/,
  );
  assert.equal(attempts, 3);
});

test('OSV refuses retry delays beyond the remaining budget and caps transient attempts', async (context) => {
  for (const [status, wait, expectedCalls] of [
    [503, '60', 1],
    [503, '0', 3],
    [403, '0', 1],
  ] as const) {
    let calls = 0;
    const fetchImpl: typeof fetch = async () => {
      calls++;
      return new Response(null, { status, headers: { 'Retry-After': wait } });
    };
    await assert.rejects(
      findVulnerabilities([{ name: 'local-fixture-package', version: '1.0.0' }], {
        cacheDirectory: tempDirectory(context),
        fetchImpl,
      }),
      new RegExp(`HTTP ${status}`),
    );
    assert.equal(calls, expectedCalls);
  }
});

test('an explicitly configured HTTPS OSV mirror has its own cache and does not follow redirects', async (context) => {
  const cacheDirectory = tempDirectory(context);
  const queries = [{ name: 'local-fixture-package', version: '1.0.0' }];
  const calls: string[] = [];
  const fetchImpl: typeof fetch = async (input, init) => {
    assert.equal(init?.redirect, 'error');
    calls.push(String(input));
    return Response.json({ results: [{}] });
  };
  const environment = isolateEnvironment(context, 'LOADWISE_OSV_URL', 'LOADWISE_OSV_CACHE_TTL_SECONDS');
  await findVulnerabilities(queries, { cacheDirectory, fetchImpl, now: 10_000 });
  environment.LOADWISE_OSV_URL = 'https://mirror.example.test';
  await findVulnerabilities(queries, { cacheDirectory, fetchImpl, now: 10_000 });
  await findVulnerabilities(queries, { cacheDirectory, fetchImpl, now: 10_001 });
  environment.LOADWISE_OSV_CACHE_TTL_SECONDS = '1';
  await findVulnerabilities(queries, { cacheDirectory, fetchImpl, now: 11_000 });
  assert.deepEqual(calls, [
    'https://api.osv.dev/v1/querybatch',
    'https://mirror.example.test/v1/querybatch',
    'https://mirror.example.test/v1/querybatch',
  ]);
  environment.LOADWISE_OSV_URL = 'http://mirror.example.test';
  await assert.rejects(findVulnerabilities(queries, { cacheDirectory, fetchImpl }), /HTTPS/);
});

test('sec deps --online prints findings with an exit code of 1, and --format json prints the report', async (context) => {
  const root = project(context, { 'package-lock.json': npmLock });
  const options = scanOptionsFor(context, { 'alpha@1.0.0': [vulnerability('GHSA-aaaa')] });
  const text = await captured(() => depsMain(['--online', root], options));
  assert.equal(text.code, 1);
  assert.match(
    text.lines[0],
    /package\.json:4:1 \[dependency-known-vulnerability #[0-9a-f]{12}\] high: alpha@1\.0\.0 has 1 known vulnerability/,
  );
  assert.match(text.lines.at(-1) ?? '', /1 file\(s\) checked, 1 finding\(s\)\./);
  const json = await captured(() => depsMain(['--online', '--format', 'json', root], options));
  const report = JSON.parse(json.lines[0]);
  assert.equal(report.findings[0].advisories[0].url, 'https://osv.dev/vulnerability/GHSA-aaaa');
});

test('sec --online adds dependency findings to the source report', async (context) => {
  const root = project(context, {
    'package-lock.json': npmLock,
    'tsconfig.json': JSON.stringify({ compilerOptions: { types: [] }, include: ['*.ts'] }),
    'a.ts': 'export const one = 1;\n',
  });
  const run = spawnSec(context, ['--online', '--json', '-p', path.join(root, 'tsconfig.json')], {
    'alpha@1.0.0': [vulnerability('GHSA-aaaa')],
  });
  assert.equal(run.status, 1, run.stderr);
  assert.match(run.stdout, /dependency-known-vulnerability/);
  assert.deepEqual(JSON.parse(run.stdout).dependencyCoverage, {
    manager: 'npm',
    lockfile: path.join(root, 'package-lock.json'),
    skippedIdentities: 0,
  });
});

test('without --online, sec, sec deps and check print one note and make no request', (context) => {
  const root = project(context, {
    'package-lock.json': npmLock,
    'tsconfig.json': JSON.stringify({ compilerOptions: { types: [] }, include: ['*.ts'] }),
    'a.ts': 'export const one = 1;\n',
  });
  for (const args of [['sec'], ['sec', 'deps'], ['check', '--only', 'sec'], ['check', '--only', 'perf,sec']]) {
    const run = spawnSync(process.execPath, [bin, ...args], { cwd: root, encoding: 'utf8', windowsHide: true });
    assert.equal(run.status, 0, run.stderr);
    assert.equal(run.stderr.match(/dependency vulnerability checks need --online/g)?.length, 1, args.join(' '));
  }
});

test('sec deps --online without a lockfile exits 2 with a message', (context) => {
  const root = project(context, {});
  const args = [bin, 'sec', 'deps', '--online', root];
  const run = spawnSync(process.execPath, args, { encoding: 'utf8', windowsHide: true });
  assert.equal(run.status, 2);
  assert.match(
    run.stderr,
    /No package-lock\.json, npm-shrinkwrap\.json, pnpm-lock\.yaml, yarn\.lock, deno\.lock, bun\.lock or Cargo\.lock found/,
  );
});

test('OSV lookup deduplicates repeated packages and handles canonical advisory id mismatches', async (context) => {
  const seenQueries: number[] = [];
  async function fetchImpl(input: string | URL | Request, init: RequestInit = {}): Promise<Response> {
    const url = String(input);
    if (url.endsWith('/v1/querybatch')) {
      const body: { queries: unknown[] } = JSON.parse(String(init.body));
      seenQueries.push(body.queries.length);
      return asResponse({ ok: true, status: 200, json: async () => ({ results: [{ vulns: [{ id: 'OLD-ID-1' }] }] }) });
    }
    return asResponse({
      ok: true,
      status: 200,
      json: async () => vulnerability('GHSA-canonical-1'),
    });
  }
  const found = await findVulnerabilities(
    [
      { name: 'alpha', version: '1.0.0' },
      { name: 'alpha', version: '1.0.0' },
    ],
    { fetchImpl, cacheDirectory: cacheDirectory(context) },
  );
  assert.deepEqual(seenQueries, [1]);
  assert.equal(found.get('alpha@1.0.0')?.[0].id, 'GHSA-canonical-1');
});

test('dependency upgrades clear every OSV interval and explicit affected version', async (context) => {
  const root = project(context, { 'package-lock.json': npmLock });
  const records = [
    vulnerability('MULTIPLE', {
      affected: [
        {
          package: { name: 'alpha', ecosystem: 'npm' },
          ranges: [
            {
              type: 'SEMVER',
              events: [{ fixed: '2.5.0' }, { introduced: '0' }, { fixed: '1.5.0' }, { introduced: '2.0.0' }],
            },
          ],
        },
      ],
    }),
    vulnerability('SECOND', {
      affected: [
        {
          package: { name: 'alpha', ecosystem: 'npm' },
          ranges: [{ type: 'ECOSYSTEM', events: [{ introduced: '0' }, { fixed: '2.1.0' }] }],
        },
      ],
    }),
  ];
  async function scan(recordsToCheck: OsvRecord[]) {
    const report = await scanDependencies(root, scanOptionsFor(context, { 'alpha@1.0.0': recordsToCheck }));
    return findingOfPackage(report.findings, 'alpha');
  }
  assert.equal((await scan(records)).fixedVersion, '2.5.0');
  const mixed = vulnerability('MIXED', {
    affected: [
      {
        package: { name: 'alpha', ecosystem: 'npm' },
        ranges: [
          { type: 'GIT', events: [{ introduced: '0' }, { fixed: 'abc123' }] },
          { type: 'SEMVER', events: [{ introduced: '0' }, { fixed: '2.0.0' }] },
        ],
      },
    ],
  });
  assert.equal((await scan([mixed])).fixedVersion, '2.0.0');
  assert.equal(
    (
      await scan([
        ...records,
        vulnerability('ENUM', {
          affected: [{ package: { name: 'alpha', ecosystem: 'npm' }, versions: ['1.0.0', '2.5.0+build'] }],
        }),
      ])
    ).fixedVersion,
    undefined,
  );
  for (const range of [
    JSON.parse('null'),
    { type: 'SEMVER', events: [{ introduced: '0' }] },
    { type: 'SEMVER', events: [{ introduced: '0' }, { last_affected: '2.5.0' }] },
    { type: 'GIT', events: [{ introduced: '0' }, { fixed: '2.0.0' }] },
    { type: 'SEMVER', events: [{ introduced: '0' }, { fixed: 'bad version' }] },
    { type: 'SEMVER', events: [{ fixed: '2.0.0' }] },
  ]) {
    const extra = vulnerability('UNCLEARED', {
      affected: [{ package: { name: 'alpha', ecosystem: 'npm' }, ranges: [range] }],
    });
    const finding = await scan([...records, extra]);
    assert.equal(finding.fixedVersion, undefined);
    assert.doesNotMatch(finding.message, /npm install|overrides/);
  }
  const invalidVersions = vulnerability('INVALID-VERSIONS', {
    affected: [
      {
        package: { name: 'alpha', ecosystem: 'npm' },
        // The response and the disk cache are JSON outside the type system.
        versions: JSON.parse('4'),
        ranges: [{ type: 'SEMVER', events: [{ introduced: '0' }, { fixed: '2.5.0' }] }],
      },
    ],
  });
  const invalidOptions = scanOptionsFor(context, { 'alpha@1.0.0': [...records, invalidVersions] });
  for (let read = 0; read < 2; read++) {
    const report = await scanDependencies(root, invalidOptions);
    assert.equal(findingOfPackage(report.findings, 'alpha').fixedVersion, undefined);
  }
  const nullRanges = vulnerability('NULL-RANGES', {
    affected: [
      {
        package: { name: 'alpha', ecosystem: 'npm' },
        versions: ['1.0.0'],
        ranges: JSON.parse('null'),
      },
    ],
  });
  assert.equal((await scan([...records, nullRanges])).fixedVersion, undefined);
  const bounded = vulnerability('BOUNDED', {
    affected: [
      {
        package: { name: 'alpha', ecosystem: 'npm' },
        ranges: [
          { type: 'SEMVER', events: [{ introduced: '0' }, { limit: '1.3.0' }, { limit: '2.5.0' }] },
          { type: 'SEMVER', events: [{ introduced: '0' }, { last_affected: '2.4.9' }] },
        ],
      },
    ],
  });
  assert.equal((await scan([...records, bounded])).fixedVersion, '2.5.0');
});

test('numeric prerelease identifiers use npm SemVer ordering in upgrade suggestions', async (context) => {
  const root = project(context, { 'package-lock.json': npmLock.replaceAll('1.0.0', '1.5.0-rc.2') });
  const advisory = vulnerability('PRERELEASE', {
    affected: [
      {
        package: { ecosystem: 'npm', name: 'alpha' },
        ranges: [{ type: 'SEMVER', events: [{ introduced: '0' }, { fixed: '1.5.0-rc.10' }] }],
      },
    ],
  });
  const report = await scanDependencies(root, scanOptionsFor(context, { 'alpha@1.5.0-rc.2': [advisory] }));
  assert.match(findingOfPackage(report.findings, 'alpha').message, /npm install alpha@1\.5\.0-rc\.10/);
});

test('ecosystem-aware advisory cache reuses warm npm entries without treating them as Cargo records', async (context) => {
  const environment = isolateEnvironment(context, 'LOADWISE_OSV_URL', 'LOADWISE_OSV_CACHE_TTL_SECONDS');
  const root = project(context, { 'package-lock.json': npmLock });
  const cache = cacheDirectory(context);
  const now = Date.now();
  const queries = Object.fromEntries(
    ['alpha@1.0.0', 'beta@2.0.0', '@scope/gamma@3.0.0'].map((key) => [
      key,
      { at: now, ids: key === 'alpha@1.0.0' ? ['OLD'] : [] },
    ]),
  );
  const old = {
    id: 'OLD',
    aliases: [],
    severity: [],
    withdrawn: false,
    summary: 'existing record',
    affected: [{ name: 'alpha', ranges: [{ type: 'SEMVER', events: [{ introduced: '0' }, { fixed: '1.2.0' }] }] }],
  };
  const legacyPath = path.join(cache, 'osv-npm-v1.json');
  const legacy = JSON.stringify({ queries, vulnerabilities: { OLD: { at: now, vulnerability: old } } });
  fs.writeFileSync(legacyPath, legacy);
  const npm = await scanDependencies(root, {
    cacheDirectory: cache,
    now,
    fetchImpl: async () => {
      throw new Error('warm npm scan must not make network requests');
    },
  });
  const finding = findingOfPackage(npm.findings, 'alpha');
  assert.match(finding.message, /OLD/);
  assert.equal(finding.fixedVersion, undefined);
  assert.equal(fs.existsSync(path.join(cache, 'osv-ecosystem-v2.json')), false);

  const osv = fakeOsv({
    'alpha@1.0.0': [vulnerability('OLD', { affected: [{ package: { ecosystem: 'crates.io', name: 'alpha' } }] })],
  });
  const cargo = await findVulnerabilities([{ name: 'alpha', version: '1.0.0', ecosystem: 'crates.io' }], {
    cacheDirectory: cache,
    now,
    fetchImpl: osv.fetchImpl,
  });
  assert.equal(cargo.get('crates.io:alpha@1.0.0')?.[0].affected[0].ecosystem, 'crates.io');
  assert.ok(osv.calls.some(({ url }) => url.endsWith('/v1/vulns/OLD')));
  assert.equal(fs.readFileSync(legacyPath, 'utf8'), legacy);
  assert.ok(fs.existsSync(path.join(cache, 'osv-ecosystem-v2.json')));

  const control = fakeOsv({});
  const npmPackage = [{ name: 'alpha', version: '1.0.0' }];
  const options = { cacheDirectory: cache, now, fetchImpl: control.fetchImpl };
  environment.LOADWISE_OSV_URL = 'https://mirror.example.test';
  assert.equal((await findVulnerabilities(npmPackage, options)).size, 0);
  delete environment.LOADWISE_OSV_URL;
  environment.LOADWISE_OSV_CACHE_TTL_SECONDS = '0';
  assert.equal((await findVulnerabilities(npmPackage, options)).size, 0);
  assert.deepEqual(
    control.calls.map(({ url }) => url),
    ['https://mirror.example.test/v1/querybatch', 'https://api.osv.dev/v1/querybatch'],
  );
});

test('Yarn Berry patch: protocol retains qualified coverage without replacement commands', async (context) => {
  const dependencies = {
    lodash: 'patch:lodash@npm%3A4.17.20#./.yarn/patches/lodash-npm-4.17.20.patch',
  };
  const lock = [
    '__metadata:',
    '  version: 8',
    '',
    '"lodash@patch:lodash@npm%3A4.17.20#./.yarn/patches/lodash-npm-4.17.20.patch":',
    '  version: 4.17.20',
    '  resolution: "lodash@patch:lodash@npm%3A4.17.20#./.yarn/patches/lodash-npm-4.17.20.patch"',
    '',
  ].join('\n');
  const root = project(context, {
    'package.json': JSON.stringify({ dependencies }, null, 2),
    'yarn.lock': lock,
  });
  const packages = packagesOf(root);
  assert.deepEqual(Object.keys(packages), ['lodash@4.17.20']);
  assert.equal(packages['lodash@4.17.20'].direct, true);
  assert.equal(packages['lodash@4.17.20'].patched, true);

  const { findings } = await scanDependencies(
    root,
    scanOptionsFor(context, {
      'lodash@4.17.20': [
        vulnerability('GHSA-patch', {
          affected: [
            {
              package: { ecosystem: 'npm', name: 'lodash' },
              ranges: [{ type: 'SEMVER', events: [{ introduced: '0' }, { fixed: '4.17.21' }] }],
            },
          ],
        }),
      ],
    }),
  );
  assert.equal(findings.length, 1);
  const [finding] = findings;
  assert.equal(finding.contextualReason, 'patched via Yarn patch: protocol');
  assert.match(finding.message, /Patched via Yarn patch: protocol/);
  assert.doesNotMatch(finding.message, /yarn add|resolutions/);
});

test('Yarn Berry patch: source entry keeps patched qualification unless a separate use installs it unpatched', (context) => {
  const patchRange = 'patch:lodash@npm%3A4.17.20#./.yarn/patches/lodash-npm-4.17.20.patch';
  const lockFor = (baseKey: string) =>
    [
      '__metadata:',
      '  version: 8',
      '',
      `"lodash@${patchRange}":`,
      '  version: 4.17.20',
      `  resolution: "lodash@${patchRange}"`,
      '',
      `"${baseKey}":`,
      '  version: 4.17.20',
      '  resolution: "lodash@npm:4.17.20"',
      '',
    ].join('\n');
  const sourceOnly = project(context, {
    'package.json': JSON.stringify({ dependencies: { lodash: patchRange } }),
    'yarn.lock': lockFor('lodash@npm:4.17.20'),
  });
  assert.equal(packagesOf(sourceOnly)['lodash@4.17.20'].patched, true);

  const alsoUnpatched = project(context, {
    'package.json': JSON.stringify({ dependencies: { lodash: patchRange, other: '^1.0.0' } }),
    'yarn.lock': lockFor('lodash@npm:4.17.20').replace(
      '__metadata:',
      '__metadata:\n  version: 8\n\n"other@^1.0.0":\n  version: 1.0.0\n  dependencies:\n    lodash: "npm:4.17.20"\n#',
    ),
  });
  assert.notEqual(packagesOf(alsoUnpatched)['lodash@4.17.20'].patched, true);
});

test('Yarn Berry patch: source entry ignores peer requirements but keeps quoted ranges with spaces as unpatched uses', (context) => {
  const patchRange = 'patch:lodash@npm%3A4.17.20#./.yarn/patches/lodash-npm-4.17.20.patch';
  const lockWith = (baseKey: string, otherEdges: string[]) =>
    [
      '__metadata:',
      '  version: 8',
      '',
      `"lodash@${patchRange}":`,
      '  version: 4.17.20',
      `  resolution: "lodash@${patchRange}"`,
      '',
      `"${baseKey}":`,
      '  version: 4.17.20',
      '  resolution: "lodash@npm:4.17.20"',
      '',
      '"other@^1.0.0":',
      '  version: 1.0.0',
      ...otherEdges,
      '',
    ].join('\n');
  const manifest = JSON.stringify({ dependencies: { lodash: patchRange, other: '^1.0.0' } });

  const peerOnly = project(context, {
    'package.json': manifest,
    'yarn.lock': lockWith('lodash@npm:4.17.20', ['  peerDependencies:', '    lodash: "npm:4.17.20"']),
  });
  assert.equal(packagesOf(peerOnly)['lodash@4.17.20'].patched, true);

  const peerAndDependency = project(context, {
    'package.json': manifest,
    'yarn.lock': lockWith('lodash@npm:4.17.20', [
      '  dependencies:',
      '    lodash: "npm:4.17.20"',
      '  peerDependencies:',
      '    lodash: "npm:4.17.20"',
    ]),
  });
  assert.notEqual(packagesOf(peerAndDependency)['lodash@4.17.20'].patched, true);

  const spacedRange = project(context, {
    'package.json': manifest,
    'yarn.lock': lockWith('lodash@npm:4.17.20, lodash@npm:>=4.17.0 <4.17.21', [
      '  dependencies:',
      '    lodash: "npm:>=4.17.0 <4.17.21"',
    ]),
  });
  assert.notEqual(packagesOf(spacedRange)['lodash@4.17.20'].patched, true);
});

test('pnpm v9 lockfiles written with YAML flow maps preserve production reachability and attribution', (context) => {
  const manifest = JSON.stringify({
    dependencies: { alpha: '^1.0.0' },
    devDependencies: { beta: '^2.0.0' },
  });
  const flowLock = `lockfileVersion: '9.0'

importers:
  .:
    dependencies: { alpha: { specifier: ^1.0.0, version: 1.0.0 } }
    devDependencies: { beta: { specifier: ^2.0.0, version: 2.0.0 } }

packages:
  alpha@1.0.0: { resolution: { integrity: sha512-a } }
  beta@2.0.0: { resolution: { integrity: sha512-b } }
  gamma@3.0.0: { resolution: { integrity: sha512-g } }

snapshots:
  alpha@1.0.0: { optionalDependencies: { gamma: 3.0.0 } }
  beta@2.0.0: {}
  gamma@3.0.0: {}
`;
  const root = project(context, { 'package.json': manifest, 'pnpm-lock.yaml': flowLock });
  const packages = packagesOf(root);
  assert.deepEqual(Object.keys(packages), ['alpha@1.0.0', 'beta@2.0.0', 'gamma@3.0.0']);
  assert.equal(packages['alpha@1.0.0'].direct, true);
  assert.equal(packages['alpha@1.0.0'].dev, false);
  assert.equal(packages['beta@2.0.0'].direct, true);
  assert.equal(packages['beta@2.0.0'].dev, true);
  assert.equal(packages['gamma@3.0.0'].direct, false);
  assert.equal(packages['gamma@3.0.0'].dev, false);
});
