import assert from 'node:assert/strict';
import { spawn, spawnSync } from 'node:child_process';
import { once } from 'node:events';
import { createServer } from 'node:http';
import fs from 'node:fs';
import path from 'node:path';
import { test } from 'node:test';
import type { TestContext } from 'node:test';
import type { Finding } from '../../lib/shared/types.js';
import { tempDirectory, tempProject } from '../shared/temp-project.js';
import { withReviewFirstOptIn } from '../shared/show-review-first.js';

/** An advisory as the stand-in OSV server returns it. */
interface OsvRecord {
  id: string;
  aliases: string[];
  summary: string;
  database_specific: { severity: string };
  affected: {
    package: { ecosystem: string; name: string };
    ranges: { type: string; events: Record<string, string>[] }[];
  }[];
}

const bin = path.resolve(import.meta.dirname, '../../bin/loadwise.js');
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

function vulnerability(id: string): OsvRecord {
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
  };
}

function project(context: TestContext, files: Record<string, string>) {
  return tempProject(context, withReviewFirstOptIn({ 'package.json': manifest, ...files }), {
    prefix: 'loadwise-deps-',
  });
}

// Runs `loadwise sec` against a local stand-in for OSV, which answers from `vulnerabilitiesByPackage`, with an empty
// advisory cache.
async function spawnSec(
  context: TestContext,
  args: string[],
  vulnerabilitiesByPackage: Record<string, OsvRecord[]> = {},
) {
  const server = createServer((request, response) => {
    let body = '';
    request.on('data', (chunk) => (body += chunk));
    request.on('end', () => {
      if (request.url !== '/v1/querybatch') {
        const id = decodeURIComponent(String(request.url).replace('/v1/vulns/', ''));
        const record = Object.values(vulnerabilitiesByPackage)
          .flat()
          .find((candidate) => candidate.id === id);
        response.writeHead(record ? 200 : 404).end(JSON.stringify(record ?? {}));
        return;
      }
      const { queries }: { queries: { package: { name: string }; version: string }[] } = JSON.parse(body);
      const results = queries.map((query) => ({
        vulns: (vulnerabilitiesByPackage[`${query.package.name}@${query.version}`] ?? []).map(({ id }) => ({ id })),
      }));
      response.end(JSON.stringify({ results }));
    });
  });
  server.listen(0, '127.0.0.1');
  await once(server, 'listening');
  const address = server.address();
  assert.ok(address && typeof address === 'object');
  const cache = tempDirectory(context, 'loadwise-deps-cache-');
  const child = spawn(process.execPath, [bin, 'sec', ...args], {
    windowsHide: true,
    env: {
      ...process.env,
      HOME: cache,
      LOCALAPPDATA: cache,
      XDG_CACHE_HOME: cache,
      LOADWISE_OSV_URL: `http://127.0.0.1:${address.port}`,
    },
  });
  let stdout = '';
  let stderr = '';
  child.stdout.setEncoding('utf8').on('data', (chunk) => (stdout += chunk));
  child.stderr.setEncoding('utf8').on('data', (chunk) => (stderr += chunk));
  try {
    const [status] = await once(child, 'close');
    return { status, stdout, stderr };
  } finally {
    server.close();
  }
}

test('incomplete online advisory coverage blocks security edits before they are applied', async (context) => {
  const source = "declare const res: any;\nres.cookie('session', 'x', { secure: true, sameSite: 'lax' });\n";
  const root = project(context, {
    'tsconfig.json': JSON.stringify({ compilerOptions: { types: [] }, files: ['app.ts'] }),
    'app.ts': source,
    'deno.lock': JSON.stringify({ version: '5', jsr: { '@example/library@1.0.0': { integrity: 'example' } } }),
  });
  const file = path.join(root, 'app.ts');
  const report = await spawnSec(context, ['--json', '--include-contextual', '-p', root]);
  const findings: Finding[] = JSON.parse(report.stdout).findings;
  const finding = findings.find(({ ruleId }) => ruleId === 'cookie-missing-security-flags');
  assert.ok(finding?.fixable && finding.id);
  const args = ['--fix', '--only', finding.id, '--no-format', '-p', root];
  const incomplete = await spawnSec(context, ['--online', ...args]);
  assert.equal(incomplete.status, 2, incomplete.stderr);
  assert.equal(fs.readFileSync(file, 'utf8'), source);

  const complete = await spawnSec(context, args);
  assert.equal(complete.status, 0, complete.stderr);
  assert.match(fs.readFileSync(file, 'utf8'), /httpOnly: true/);
});

test('sec --online adds dependency findings to the source report', async (context) => {
  const root = project(context, {
    'package-lock.json': npmLock,
    'tsconfig.json': JSON.stringify({ compilerOptions: { types: [] }, include: ['*.ts'] }),
    'a.ts': 'export const one = 1;\n',
  });
  const run = await spawnSec(context, ['--online', '--json', '-p', path.join(root, 'tsconfig.json')], {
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
