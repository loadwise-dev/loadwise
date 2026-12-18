import assert from 'node:assert/strict';
import test from 'node:test';
import { lint, withProgram } from './helpers.js';
import { analyzeFile } from '../../lib/performance/analyze.js';
import { BOUNDED_COLLECTION_REASON } from '../../lib/performance/analysis/collection-provenance.js';
import type { Finding, ProgramAdapter } from '../../lib/shared/types.js';

const prismaFiles = {
  'node_modules/@prisma/client/index.d.ts': "export * from '.prisma/client';",
  'node_modules/.prisma/client/index.d.ts': `export interface UserDelegate {
      findMany(args?: object): Promise<{ id: number; teamId: number }[]>;
      findUnique(options: object): Promise<{ id: number } | null>;
      update(options: object): Promise<{ id: number }>;
      deleteMany(options: object): Promise<{ count: number }>;
    }
    export declare class PrismaClient { user: UserDelegate }`,
  'node_modules/axios/index.d.ts': `
    export interface AxiosInstance { get(url: string): Promise<{ data: unknown }> }
    declare const axios: AxiosInstance;
    export default axios;`,
};
const header = `import type { PrismaClient } from '@prisma/client';
import axios from 'axios';
declare const prisma: PrismaClient;
`;

// Each finding of `ruleId` as its tier: bounded (contextual with the bounded reason), confirmed or default.
function tiers(body: string, ruleId: string): string[] {
  return lint(header + body, prismaFiles)
    .filter((finding: Finding) => finding.ruleId === ruleId)
    .map((finding: Finding) => {
      if (finding.contextualReason === BOUNDED_COLLECTION_REASON) {
        assert.equal(finding.confidence, undefined);
        return 'bounded';
      }
      if (finding.contextualReason) return 'contextual';
      if (finding.confidence === 'confirmed') {
        assert.ok(finding.confidenceReason);
        return 'confirmed';
      }
      return 'default';
    });
}

const prismaRule = 'prisma-query-in-loop';
const httpRule = 'sequential-http-in-loop';
const findRule = 'array-repeated-find';

test('a Prisma query in a loop over database rows is confirmed', () => {
  const source = `export async function run() {
      const users = await prisma.user.findMany();
      for (const user of users) await prisma.user.findUnique({ where: { id: user.teamId } });
    }`;
  assert.deepEqual(tiers(source, prismaRule), ['confirmed']);
});

test('a Prisma write with a per-row payload over database rows is not confirmed', () => {
  const source = `export async function run() {
      const users = await prisma.user.findMany();
      for (const user of users) await prisma.user.update({ where: { id: user.id }, data: { teamId: user.teamId + 1 } });
    }`;
  assert.deepEqual(tiers(source, prismaRule), ['default']);
});

test('a Prisma delete over database rows is confirmed only for a key-only predicate', () => {
  const loop = (where: string) => `export async function run(needle: string) {
      const users = await prisma.user.findMany();
      for (const user of users) await prisma.user.deleteMany({ where: ${where} });
    }`;
  assert.deepEqual(tiers(loop('{ id: user.id }'), prismaRule), ['confirmed']);
  for (const where of ['{ name: { contains: needle } }', '{ id: user.id, teamId: user.teamId }', 'filter']) {
    assert.deepEqual(tiers(loop(where).replace('needle: string', 'needle: string, filter: object'), prismaRule), [
      'default',
    ]);
  }
});

test('a Prisma query in a loop over request input is confirmed with the request named', () => {
  const source = `export async function handler(req: any) {
      for (const id of req.body.ids) await prisma.user.findUnique({ where: { id } });
    }`;
  const [finding] = lint(header + source, prismaFiles).filter((entry: Finding) => entry.ruleId === prismaRule);
  assert.equal(finding.confidence, 'confirmed');
  assert.match(String(finding.confidenceReason), /request input/);
});

test('a Prisma loop in operator tooling is not confirmed', () => {
  const source = `async function main() {
      const users = await prisma.user.findMany();
      for (const user of users) await prisma.user.findUnique({ where: { id: user.teamId } });
    }
    main().then(() => process.exit(0)).catch(() => process.exit(1));`;
  const [finding] = lint(
    header + 'declare const process: { exit(code: number): never };\n' + source,
    prismaFiles,
  ).filter((entry: Finding) => entry.ruleId === prismaRule);
  assert.match(String(finding.contextualReason), /operator tooling/);
  assert.equal(finding.confidence, undefined);
});

function migrationLoopConfidence(fileName: string) {
  const source = `export async function run() {
      const users = await prisma.user.findMany();
      for (const user of users) await prisma.user.findUnique({ where: { id: user.teamId } });
    }`;
  const findings = withProgram(
    'export {};',
    { ...prismaFiles, [fileName]: header + source },
    (program: ProgramAdapter) => {
      const sourceFile = program
        .getSourceFiles?.()
        .find((file) => file.fileName.replaceAll('\\', '/').endsWith(fileName));
      assert.ok(sourceFile, fileName);
      return analyzeFile(program, sourceFile).filter((entry: Finding) => entry.ruleId === prismaRule);
    },
  );
  assert.equal(findings.length, 1, fileName);
  return findings[0].confidence;
}

test('a Prisma loop in a data migration script is not confirmed', () => {
  for (const fileName of ['src/migrate-users.ts', 'src/users.migration.ts', 'migrations/a.ts', 'migration/b.ts'])
    assert.equal(migrationLoopConfidence(fileName), undefined, fileName);
});

test('app code named after migrations keeps its confirmation', () => {
  for (const fileName of [
    'src/migration.service.ts',
    'src/migrations.controller.ts',
    'src/migration-worker.ts',
    'src/routes/migrate-users.controller.ts',
    'src/migrate-users.routes.ts',
    'src/migrate-users.handler.ts',
  ])
    assert.equal(migrationLoopConfidence(fileName), 'confirmed', fileName);
});

test('a Prisma query over a fixed list larger than the literal cutoff is moved to review', () => {
  const source = `const TEAM_IDS = [1, 2, 3, 4, 5, 6, 7, 8];
    export async function run() {
      for (const id of TEAM_IDS) await prisma.user.findUnique({ where: { id } });
    }`;
  assert.deepEqual(tiers(source, prismaRule), ['bounded']);
});

test('a fixed inner list inside a loop over database rows is not bounded', () => {
  const source = `export async function run() {
      const users = await prisma.user.findMany();
      for (const user of users) {
        for (const role of ['a', 'b', 'c', 'd', 'e', 'f']) await prisma.user.findUnique({ where: { id: user.id, role } });
      }
    }`;
  assert.deepEqual(tiers(source, prismaRule), ['confirmed']);
});

test('an untraced loop domain keeps the default tier without confirmation', () => {
  const source = `export async function run(ids: number[]) {
      for (const id of ids) await prisma.user.findUnique({ where: { id } });
    }`;
  const ambient = `declare const ids: number[];
    export async function run() {
      for (const id of ids) await prisma.user.findUnique({ where: { id } });
    }`;
  assert.deepEqual(tiers(source, prismaRule), ['default']);
  assert.deepEqual(tiers(ambient, prismaRule), ['default']);
});

test('a parameter every caller fills with a small literal is bounded', () => {
  const source = `async function load(ids: number[]) {
      for (const id of ids) await prisma.user.findUnique({ where: { id } });
    }
    export async function run() { await load([1, 2, 3, 4, 5, 6, 7]); }`;
  assert.deepEqual(tiers(source, prismaRule), ['bounded']);
});

test('sequential HTTP over request input is confirmed, over a fixed list is bounded', () => {
  const fromRequest = `export async function handler(req: any) {
      for (const url of req.body.urls) await axios.get(url);
    }`;
  const fixed = `const URLS = ['/a', '/b'];
    export async function run() {
      for (const url of URLS) await axios.get(url);
    }`;
  assert.deepEqual(tiers(fromRequest, httpRule), ['confirmed']);
  assert.deepEqual(tiers(fixed, httpRule), ['bounded']);
});

test('sequential HTTP over an HTTP list response stays default and unconfirmed', () => {
  const source = `export async function run() {
      const page = await axios.get('/users');
      const users = (page.data as { items: string[] }).items;
      for (const user of users) await axios.get(user);
    }`;
  assert.deepEqual(tiers(source, httpRule), ['default']);
});

test('sequential HTTP in a loop with an untraced domain keeps the default tier', () => {
  const source = `export async function run(urls: string[]) {
      for (const url of urls) await axios.get(url);
    }`;
  assert.deepEqual(tiers(source, httpRule), ['default']);
});

test('repeated find is confirmed only when both the loop and the searched list are large', () => {
  const bothLarge = `export async function run() {
      const users = await prisma.user.findMany();
      const teams = await prisma.user.findMany();
      return users.map((user) => teams.find((team) => team.id === user.teamId));
    }`;
  const listUnknown = `export async function run(teams: { id: number }[]) {
      const users = await prisma.user.findMany();
      return users.map((user) => teams.find((team) => team.id === user.teamId));
    }`;
  assert.deepEqual(tiers(bothLarge, findRule), ['confirmed']);
  assert.deepEqual(tiers(listUnknown, findRule), ['default']);
});

test('repeated find walked over a fixed list of keys is bounded', () => {
  const source = `async function pick(keys: number[]) {
      const teams = await prisma.user.findMany();
      return keys.map((key) => teams.find((team) => team.id === key));
    }
    export async function run() { return pick([1, 2, 3, 4, 5, 6]); }`;
  assert.deepEqual(tiers(source, findRule), ['bounded']);
});
