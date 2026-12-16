import assert from 'node:assert/strict';
import test from 'node:test';
import { lint } from './helpers.js';
import type { Finding } from '../../lib/shared/types.js';
import { reasonOf } from '../types/finding-reason.js';
import { lineOfFinding } from '../types/finding-line.js';

const typeorm = {
  'node_modules/typeorm/index.d.ts': `export class Repository<T> {
      find(options?: object): Promise<T[]>;
      findOne(options: object): Promise<T | null>;
      save(entity: T): Promise<T>;
      update(criteria: object | string, values: object): Promise<object>;
    }
    export class EntityManager {
      update(target: Function, criteria: object, values: object): Promise<object>;
      transaction<T>(work: (manager: EntityManager) => Promise<T>): Promise<T>;
    }
    export class DataSource { transaction<T>(work: (manager: EntityManager) => Promise<T>): Promise<T> }`,
  'node_modules/bullmq/index.d.ts': 'export class Queue { add(name: string, data: object): Promise<object> }',
};

// Each line marked `// <label>` must be reported, contextual exactly when the label is not
// `default`.
function contextsByMarker(source: string, ruleId: string) {
  const findings = lint(source, typeorm).filter((finding: Finding) => finding.ruleId === ruleId);
  const lines = source.split('\n');
  return findings.map((finding: Finding) => [
    /\/\/ (\S+)$/.exec(lines[lineOfFinding(finding) - 1])?.[1],
    finding.contextualReason ? 'contextual' : 'default',
  ]);
}

test('package metadata loops retain warnings for arbitrary inputs and unrelated plan calls', () => {
  const source = `import { Repository } from 'typeorm';
    type PluginManifest = { locales: string[] };
    declare const records: Repository<{ id: string }>;
    declare function computeTranslationPlan(input: object): { updates: { id: string }[] };
    declare function getScreenshotPaths(input: object): string[];
    export async function sync({ translations }: { translations: PluginManifest | undefined }) {
      if (!translations) return;
      const { updates } = computeTranslationPlan({ translations });
      await Promise.all(updates.map(row => records.update(row.id, {})));
      for (const path of getScreenshotPaths(translations)) await records.update(path, {});
    }`;
  const contexts = (code: string) => contextsByMarker(code, 'orm-query-in-loop').map(([, reason]) => reason);
  assert.deepEqual(contexts(source), ['contextual', 'contextual']);
  assert.deepEqual(contexts(source.replaceAll('PluginManifest', 'UserData')), ['default', 'default']);
  assert.deepEqual(contexts(source.replaceAll('TranslationPlan', 'ImportPlan')), ['default', 'contextual']);
  assert.deepEqual(contexts(source.replaceAll('ScreenshotPaths', 'UserIds')), ['contextual', 'default']);
  assert.deepEqual(contexts(source.replaceAll('updates', 'unrelatedRows')), ['default', 'contextual']);
  assert.deepEqual(contexts(source.replace('Plan({ translations })', 'Plan({ translations, records })')), [
    'default',
    'contextual',
  ]);
});

test('ancestor paths are contextual and preserve prepend order in advice', () => {
  const source = `export function path(nodes: {id:string, parentId:string | null, name:string}[], current: string | null) {
    let names: string[] = [];
    while (current) {
      const node = nodes.find(item => item.id === current);
      if (!node) break;
      names = [node.name, ...names];
      current = node.parentId;
    }
    return names;
  }`;
  const copy = (code: string) => {
    const finding = lint(code).find(({ ruleId }) => ruleId === 'loop-copy-accumulator');
    assert.ok(finding);
    return finding;
  };
  assert.match(copy(source).contextualReason ?? '', /parent links/);
  assert.match(copy(source).message, /reverse/);
  assert.equal(copy(source.replaceAll('parentId', 'nextId')).contextualReason, undefined);
  assert.equal(copy(source.replace('item.id === current', 'item.id === "fixed"')).contextualReason, undefined);
});

test('a catch that can handle a failed item adds context; an unconditional rethrow stays default', () => {
  const source = `import { Repository } from 'typeorm';
    declare const users: Repository<{ id: string }>;
    export async function importRows(rows: { id: string }[], errors: string[]) {
      for (const row of rows) {
        try {
          await users.save(row); // contextual
        } catch (error) {
          errors.push(String(error));
        }
      }
      for (const row of rows) {
        try {
          await users.save(row); // contextual
        } catch (error) {
          if (error instanceof TypeError) continue;
          throw error;
        }
      }
      for (const row of rows) {
        try {
          await users.save(row); // default
        } catch (error) {
          throw error;
        }
      }
    }`;
  assert.deepEqual(contextsByMarker(source, 'orm-query-in-loop'), [
    ['contextual', 'contextual'],
    ['contextual', 'contextual'],
    ['default', 'default'],
  ]);
  const [isolated] = lint(source, typeorm).filter((finding: Finding) => finding.ruleId === 'orm-query-in-loop');
  assert.match(reasonOf(isolated), /preserve which failures let processing continue/);
});

test('Promise.allSettled over a map keeps failures apart and is contextual; Promise.all is not', () => {
  const source = `import { Repository } from 'typeorm';
    declare const users: Repository<{ id: string }>;
    export async function mark(rows: { id: string }[]) {
      await Promise.allSettled(rows.map((row) => users.update(row.id, { seen: true }))); // contextual
      await Promise.all(rows.map((row) => users.update(row.id, { seen: true }))); // default
    }`;
  const findings = lint(source, typeorm).filter((finding: Finding) => finding.ruleId === 'orm-query-in-loop');
  assert.deepEqual(
    findings.map((finding: Finding) => Boolean(finding.contextualReason)),
    [true, false],
  );
  assert.match(reasonOf(findings[0]), /Promise\.allSettled/);
  for (const finding of findings) {
    assert.match(finding.message, /starts them at once, so the waits overlap/);
    assert.doesNotMatch(finding.message, /adding a round trip each time/);
  }
});

test('a scheduled job over one capped page is contextual; an uncapped or unscheduled loop stays default', () => {
  const source = `import { Repository } from 'typeorm';
    import { Queue } from 'bullmq';
    declare const Cron: (expression: string) => MethodDecorator;
    declare const runs: Repository<{ id: string }>;
    declare const queue: Queue;
    export class Sweeper {
      @Cron('* * * * *')
      async tick() {
        await this.sweep();
        const all = await runs.find();
        for (const run of all) await queue.add('resume', run); // default
      }
      async sweep() {
        const due = await runs.find({ take: 100 });
        for (const run of due) await queue.add('resume', run); // contextual
      }
      async onRequest() {
        const due = await runs.find({ take: 100 });
        for (const run of due) await queue.add('resume', run); // default
      }
    }`;
  assert.deepEqual(contextsByMarker(source, 'queue-add-in-loop'), [
    ['default', 'default'],
    ['contextual', 'contextual'],
    ['default', 'default'],
  ]);
});

test('index-derived positions under a unique index are contextual renumbering', () => {
  const source = `import { EntityManager } from 'typeorm';
    declare class Session { id: string; position: number }
    export async function renumber(em: EntityManager, sessions: Session[]) {
      for (const [index, session] of sessions.entries()) {
        await em.update(Session, { id: session.id }, { position: sessions.length + index + 1 }); // contextual
      }
      for (const session of sessions) {
        await em.update(Session, { id: session.id }, { position: session.position + 1 }); // contextual
      }
      for (const session of sessions) {
        await em.update(Session, { id: session.id }, { archived: true }); // default
      }
    }`;
  assert.deepEqual(contextsByMarker(source, 'orm-query-in-loop'), [
    ['contextual', 'contextual'],
    ['contextual', 'contextual'],
    ['default', 'default'],
  ]);
});

test('the children of one record loaded by key are contextual; a loaded list is not', () => {
  const source = `import { Repository } from 'typeorm';
    declare const orders: Repository<{ id: string; items: { id: string }[] }>;
    declare const lines: Repository<{ id: string }>;
    export async function settle(id: string) {
      const loaded = await orders.findOne({ where: { id }, relations: { items: true } });
      if (!loaded) return;
      for (const item of loaded.items) await lines.save(item); // contextual
      const all = await orders.find();
      for (const each of all) await lines.save(each); // default
    }`;
  assert.deepEqual(contextsByMarker(source, 'orm-query-in-loop'), [
    ['contextual', 'contextual'],
    ['default', 'default'],
  ]);
});
